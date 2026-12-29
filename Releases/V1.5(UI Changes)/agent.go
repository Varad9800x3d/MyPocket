// The price agent. For each condition it reads that marketplace's own page. If
// it cannot, it searches the web for the same marketplace's listings instead.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const enough = 3 // listings per condition before the agent stops looking

type link struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

type column struct {
	Name       string  `json:"name"`
	Source     string  `json:"source"`
	Note       string  `json:"note"`
	Typical    float64 `json:"typical"`
	Low        float64 `json:"low"`
	High       float64 `json:"high"`
	Confidence string  `json:"confidence"`
	Offers     []offer `json:"offers"`
	Links      []link  `json:"links"`
}

type priceReport struct {
	Item     string    `json:"item"`
	Region   string    `json:"region"`
	Columns  []*column `json:"columns"`
	Steps    []string  `json:"steps"`
	Warnings []string  `json:"warnings"`
	Checked  time.Time `json:"checked"`
}

type collector struct {
	q      query
	reg    region
	cond   condition
	seen   map[string]bool
	offers []offer
	pages  []hit // right item, but no price in the search result
}

func (c *collector) keep(h hit, price float64) {
	u, err := url.Parse(h.url)
	if err != nil || len(c.offers) >= 30 {
		return
	}
	c.offers = append(c.offers, offer{price, h.url, strings.TrimPrefix(u.Hostname(), "www."), h.title})
}

// addListings keeps the listings from a shop page that are this item.
func (c *collector) addListings(list []listing) (kept int) {
	before := len(c.offers)
	for _, l := range list {
		key := l.url + "|" + l.title
		if c.seen[key] || l.price <= 0 {
			continue
		}
		c.seen[key] = true
		if !relevant(c.q, l.title) || accessory(c.q, l.title) || wrongItem(c.q, l.title) || tradeInRe.MatchString(l.title) {
			continue
		}
		if c.cond == condNew && !fits(condNew, l.title, "") {
			continue
		}
		c.keep(hit{title: l.title, url: l.url}, l.price)
	}
	return len(c.offers) - before
}

// add judges one search result, which is less tidy than a shop's own page.
func (c *collector) add(h hit) {
	if c.seen[h.url] {
		return
	}
	c.seen[h.url] = true
	u, err := url.Parse(h.url)
	if err != nil {
		return
	}
	head := h.title + " " + u.Hostname() + " " + u.Path
	start := h.snippet
	if len(start) > 200 {
		start = start[:200]
	}
	// The title itself must name the item: a mention in the link or further down
	// is not enough. A model code such as WH-1000XM4 can stand without the brand.
	named := c.q
	if slices.ContainsFunc(named.models, hasLetter) {
		named.words = nil
	}
	if !relevant(named, h.title) || !relevant(c.q, head+" "+start) || accessory(c.q, h.title) || otherVariant(c.q, h.title) ||
		otherCapacity(c.q, h.title) || newsRe.MatchString(h.title) || tradeInRe.MatchString(head) ||
		!fits(c.cond, head, h.snippet) {
		return
	}
	if price := headline(c.q, findPrices(h.title+"\n"+h.snippet, c.reg)); price > 0 {
		c.keep(h, price)
	} else {
		c.pages = append(c.pages, h)
	}
}

// headline is the first price that belongs to this item: the one a listing
// leads with. For a range it is the middle.
func headline(q query, prices []priceHit) float64 {
	skipping := false
	for i, p := range prices {
		// A short label says nothing new, so the last decision stands.
		if len(squash(p.label)) >= 5 {
			skipping = wrongItem(q, p.label)
		}
		if skipping {
			continue
		}
		if i+1 < len(prices) && prices[i+1].upper {
			return (p.value + prices[i+1].value) / 2
		}
		return p.value
	}
	return 0
}

var blockPageRe = re(`enter the characters you see|type the characters|are you a robot|not a robot|verify (?:that )?you are (?:a )?human|access denied|pardon our interruption|unusual traffic`)

// isBlockPage spots a "prove you are human" page sent in place of results. Such
// pages are short; a real page may mention robots somewhere in its small print.
func isBlockPage(body string) bool {
	text := visibleText(hiddenRe.ReplaceAllString(body, " "))
	return len(text) < 3000 && blockPageRe.MatchString(text)
}

type shopResult struct {
	page    string // the page that had the listings
	problem string // why there were none
	loaded  bool
	refused bool
}

// readShop reads the marketplace's own pages.
func (c *collector) readShop(ctx context.Context, s site, urls []string, step func(string, ...any)) (r shopResult) {
	r.problem = s.name + " had no matching listing on the page"
	for _, link := range urls {
		if ctx.Err() != nil {
			return
		}
		body, err := getPage(ctx, link, c.reg)
		var list []listing
		if err == nil {
			r.loaded = true
			list = s.read(body, link, c.reg)
			if len(list) == 0 && isBlockPage(body) {
				err = errBlocked
			}
		}
		switch {
		case errors.Is(err, errRobots): // other pages may still be allowed
			r.problem = s.name + "'s rules do not allow programs to read that page"
		case errors.Is(err, errBlocked):
			r.problem, r.refused = s.name+" refused the request", true
		case errors.Is(err, errNotFound):
			step("%s: no page at %s", s.name, link)
			continue
		case err != nil:
			r.problem = s.name + " could not be loaded"
			step("%s: could not load %s (%v)", s.name, link, err)
			continue
		default:
			n := c.addListings(list)
			step("%s: read %s, %d of %d listings are this item", s.name, link, n, len(list))
			if n > 0 {
				r.page = link
				return
			}
			continue
		}
		step("%s", r.problem)
		return
	}
	return
}

// viaSearch looks for the same shop's pages through a search site. A shop
// that refused is not visited again.
func (c *collector) viaSearch(ctx context.Context, s *searcher, st site, item string, refused bool, step func(string, ...any)) (answered bool) {
	words := "site:" + st.domain + " " + item + [...]string{" price", " used", " refurbished"}[c.cond]
	hits, engine, err := s.search(ctx, words)
	if err != nil {
		step("%s: search for %q failed (%v)", st.name, words, err)
		return false
	}
	before := len(c.offers)
	for _, h := range hits {
		if st.owns(h.url) {
			c.add(h)
		}
	}
	step("%s: searched %s for %q, kept %d of %d results", st.name, engine, words, len(c.offers)-before, len(hits))
	if !refused && len(c.offers) < enough && len(c.pages) > 0 && ctx.Err() == nil {
		opened, priced := c.openPages(ctx)
		step("%s: listing pages opened: %d, with a usable price: %d", st.name, opened, priced)
	}
	return len(hits) > 0
}

// openPages reads up to four listing pages at once.
func (c *collector) openPages(ctx context.Context) (opened, priced int) {
	list := c.pages[:min(4, len(c.pages))]
	prices := make([]float64, len(list))
	var wg sync.WaitGroup
	for i, h := range list {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if p, ok := pagePrice(ctx, h, c.q, c.reg, c.cond); ok {
				prices[i] = p
			}
		}()
	}
	wg.Wait()
	for i, h := range list {
		if prices[i] > 0 {
			c.keep(h, prices[i])
			priced++
		}
	}
	return len(list), priced
}

func runAgent(ctx context.Context, item string, reg region) *priceReport {
	q := parseQuery(item)
	rep := &priceReport{Item: item, Region: reg.code, Checked: time.Now(), Steps: []string{}, Warnings: []string{}}
	step := func(format string, a ...any) { rep.Steps = append(rep.Steps, fmt.Sprintf(format, a...)) }
	s := &searcher{reg: reg, refused: map[string]bool{}}
	names := [...]string{"New", "Second hand", "Refurbished"}
	var cols []*collector
	reached := false

	for c := condNew; c <= condRefurb; c++ {
		col := &collector{q: q, reg: reg, cond: c, seen: map[string]bool{}}
		cols = append(cols, col)
		st := siteFor(c, reg)
		urls := st.urls(c, item, reg)
		shop := col.readShop(ctx, st, urls, step)
		reached = reached || shop.loaded

		out := &column{Name: names[c], Source: st.name}
		if st.name == "Cashify" && len(col.offers) > 0 {
			out.Note = "Cashify's own price; storage and condition change it."
		}
		if len(col.offers) == 0 && ctx.Err() == nil {
			if col.viaSearch(ctx, s, st, item, shop.refused, step) {
				reached = true
			}
			if len(col.offers) > 0 {
				out.Note = shop.problem + ", so these come from web search results about " + st.name + "."
			} else {
				out.Note = shop.problem + "."
			}
		}
		page := shop.page
		if page == "" {
			page = urls[len(urls)-1]
		}
		words := [...]string{" price", " second hand", " refurbished"}
		out.Links = []link{{st.name, page}, {"Web search", "https://duckduckgo.com/?q=" + url.QueryEscape(item+words[c]) + "&kl=" + reg.ddg}}
		rep.Columns = append(rep.Columns, out)
	}

	aiCheck(ctx, item, cols, step)

	newPrice := 0.0
	for c, col := range cols {
		out := rep.Columns[c]
		ceiling := 0.0 // the new price limits the other two
		if condition(c) != condNew {
			ceiling = newPrice
		}
		out.Offers, out.Typical, out.Low, out.High, out.Confidence = summarise(col.offers, ceiling)
		if out.Offers == nil {
			out.Offers = []offer{}
		}
		if condition(c) == condNew && len(out.Offers) >= 2 {
			newPrice = out.Typical
		}
	}

	if !reached {
		rep.Warnings = append(rep.Warnings, "Nothing could be read. Check your internet connection, or wait a few minutes and try again. The shop links below still work.")
	}
	n, u, r := rep.Columns[0].Typical, rep.Columns[1].Typical, rep.Columns[2].Typical
	if n > 0 && (u > n || r > n) {
		rep.Warnings = append(rep.Warnings, "A second-hand or refurbished price came out higher than new. Open the links before trusting these numbers.")
	}
	return rep
}

// ---------- the page's request ----------

var (
	priceMu sync.Mutex // one check at a time, which also guards the cache
	cache   = map[string]*priceReport{}
)

func handlePrice(w http.ResponseWriter, r *http.Request, origin string) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if r.Header.Get("Origin") != origin || r.Header.Get("Content-Type") != "application/json" {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	var in struct{ Item, Region string }
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&in); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	item := strings.Join(strings.Fields(in.Item), " ")
	reg, ok := regions[in.Region]
	if n := utf8.RuneCountInString(item); !ok || n < 2 || n > 80 || squash(item) == "" {
		http.Error(w, "Enter an item name (2 to 80 letters) and pick a country.", http.StatusBadRequest)
		return
	}
	if !priceMu.TryLock() {
		http.Error(w, "A price check is already running. Try again in a moment.", http.StatusTooManyRequests)
		return
	}
	defer priceMu.Unlock()

	key := reg.code + "|" + strings.ToLower(item)
	rep := cache[key]
	if rep == nil || time.Since(rep.Checked) > 30*time.Minute {
		ctx, cancel := context.WithTimeout(r.Context(), 100*time.Second)
		defer cancel()
		rep = runAgent(ctx, item, reg)
		if r.Context().Err() != nil { // the user closed the box
			return
		}
		found := false
		for _, c := range rep.Columns {
			found = found || c.Typical > 0
		}
		if found {
			if len(cache) > 100 {
				clear(cache)
			}
			cache[key] = rep
		}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(rep)
}

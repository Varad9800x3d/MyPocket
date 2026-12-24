// The price agent. For each condition it searches, reads the results, and if it
// has not found enough it searches differently and then opens listing pages.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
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
	hosts  map[string]int
	offers []offer
	pages  []hit // right item, but no price in the search result
}

func (c *collector) keep(h hit, price float64) {
	u, err := url.Parse(h.url)
	if err != nil {
		return
	}
	host := strings.TrimPrefix(u.Hostname(), "www.")
	if c.hosts[host] >= 2 { // one shop must not decide the price
		return
	}
	c.hosts[host]++
	c.offers = append(c.offers, offer{price, h.url, host, h.title})
}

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
	if !relevant(c.q, head+" "+start) || accessory(c.q, h.title) || otherVariant(c.q, h.title) ||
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

func searches(c condition, item string, reg region) []string {
	switch c {
	case condNew:
		return []string{item + " price " + reg.name, "buy " + item + " online " + reg.name}
	case condUsed:
		second := "used " + item + " for sale " + reg.name
		if reg.code == "IN" {
			second = item + " used OLX"
		}
		return []string{item + " second hand price " + reg.name, second}
	default:
		return []string{item + " refurbished price " + reg.name, item + " renewed buy " + reg.name}
	}
}

func shopLinks(c condition, item string, reg region) []link {
	q := url.QueryEscape(item)
	var l []link
	switch {
	case reg.code == "IN" && c == condNew:
		l = []link{{"Amazon", "https://" + reg.amazon + "/s?k=" + q}, {"Flipkart", "https://www.flipkart.com/search?q=" + q}}
	case reg.code == "IN" && c == condUsed:
		slug := strings.Trim(strings.ReplaceAll(spaced(item), " ", "-"), "-")
		l = []link{{"OLX", "https://www.olx.in/items/q-" + url.PathEscape(slug)}}
	case reg.code == "IN":
		l = []link{{"Amazon Renewed", "https://" + reg.amazon + "/s?k=" + q + "+renewed"}, {"Flipkart", "https://www.flipkart.com/search?q=" + q + "+refurbished"}}
	default:
		ids := [...]string{"1000", "3000", "2010%7C2020%7C2030%7C2500"}
		l = []link{{"eBay", "https://" + reg.ebay + "/sch/i.html?_nkw=" + q + "&LH_ItemCondition=" + ids[c]}}
		if c == condNew {
			l = append(l, link{"Amazon", "https://" + reg.amazon + "/s?k=" + q})
		}
	}
	words := [...]string{" price", " second hand", " refurbished"}
	return append(l, link{"Web search", "https://duckduckgo.com/?q=" + url.QueryEscape(item+words[c]) + "&kl=" + reg.ddg})
}

func runAgent(ctx context.Context, item string, reg region) *priceReport {
	q := parseQuery(item)
	rep := &priceReport{Item: item, Region: reg.code, Checked: time.Now(), Steps: []string{}, Warnings: []string{}}
	step := func(format string, a ...any) { rep.Steps = append(rep.Steps, fmt.Sprintf(format, a...)) }
	s := &searcher{reg: reg, refused: map[string]bool{}}
	names := [...]string{"New", "Second hand", "Refurbished"}
	var cols []*collector
	answered := false

	for c := condNew; c <= condRefurb; c++ {
		col := &collector{q: q, reg: reg, cond: c, seen: map[string]bool{}, hosts: map[string]int{}}
		cols = append(cols, col)
		for _, words := range searches(c, item, reg) {
			if len(col.offers) >= enough || ctx.Err() != nil {
				break
			}
			hits, site, err := s.search(ctx, words)
			if err != nil {
				step("%s: search for %q failed (%v)", names[c], words, err)
				continue
			}
			if len(hits) == 0 {
				step("%s: nothing found for %q", names[c], words)
				continue
			}
			answered = true
			before := len(col.offers)
			for _, h := range hits {
				col.add(h)
			}
			step("%s: searched %s for %q, kept %d of %d results", names[c], site, words, len(col.offers)-before, len(hits))
		}
		if len(col.offers) < enough && len(col.pages) > 0 && ctx.Err() == nil {
			opened, priced := col.openPages(ctx)
			step("%s: opened %d listing pages, %d had a usable price", names[c], opened, priced)
		}
	}

	aiCheck(ctx, item, cols, step)

	newPrice := 0.0
	for c, col := range cols {
		out := &column{Name: names[c], Links: shopLinks(condition(c), item, reg)}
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
		rep.Columns = append(rep.Columns, out)
	}

	if !answered {
		rep.Warnings = append(rep.Warnings, "No search results came back. Check your internet connection, or wait a few minutes and try again. The shop links below still work.")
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

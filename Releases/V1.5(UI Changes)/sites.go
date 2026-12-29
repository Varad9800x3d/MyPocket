// The marketplaces the agent reads: Amazon for new, OLX or eBay for second
// hand, Cashify or eBay for refurbished. eBay has no Indian site and Cashify
// and OLX are the Indian choices, so the pick depends on the country.
package main

import (
	"encoding/json"
	"html"
	"net/url"
	"regexp"
	"strings"
)

type site struct {
	name, domain string
	product      *regexp.Regexp // links to one listing; group 1 identifies it
	box          *regexp.Regexp // marks a listing's box, when the site has that
}

var (
	amazonItem = regexp.MustCompile(`/(?:dp|gp/product)/([A-Z0-9]{10})`)
	olxItem    = regexp.MustCompile(`/item/[^"'?#]*-iid-(\d+)`)
	ebayItem   = regexp.MustCompile(`/itm/(?:[^"'?#/]*/)?(\d{9,})`)
	amazonBox  = regexp.MustCompile(`data-asin="([A-Z0-9]{10})"`)
)

func siteFor(c condition, reg region) site {
	switch {
	case c == condNew:
		return site{"Amazon", strings.TrimPrefix(reg.amazon, "www."), amazonItem, amazonBox}
	case reg.code != "IN":
		return site{"eBay", strings.TrimPrefix(reg.ebay, "www."), ebayItem, nil}
	case c == condUsed:
		return site{"OLX", "olx.in", olxItem, nil}
	}
	return site{"Cashify", "cashify.in", nil, nil}
}

func slug(s string) string { return strings.ReplaceAll(strings.TrimSpace(spaced(s)), " ", "-") }

// urls are the pages to read for this item, best first.
func (s site) urls(c condition, item string, reg region) []string {
	q := url.QueryEscape(item)
	switch s.name {
	case "Amazon":
		return []string{"https://" + reg.amazon + "/s?k=" + q}
	case "OLX":
		return []string{"https://www.olx.in/items/q-" + url.PathEscape(slug(item))}
	case "eBay":
		ids := "3000" // used
		if c == condRefurb {
			ids = "2000%7C2010%7C2020%7C2030%7C2500"
		}
		// LH_BIN leaves out auctions, whose current bid is not a price.
		return []string{"https://" + reg.ebay + "/sch/i.html?_nkw=" + q + "&LH_BIN=1&LH_ItemCondition=" + ids}
	}
	return cashifyPages(item)
}

// owns reports whether a search result is a page of this site worth reading.
func (s site) owns(link string) bool {
	u, err := url.Parse(link)
	if err != nil {
		return false
	}
	h := u.Hostname()
	if h != s.domain && !strings.HasSuffix(h, "."+s.domain) {
		return false
	}
	switch s.name {
	case "Amazon": // product pages only; its search pages mix many items
		return s.product.MatchString(u.Path)
	case "eBay":
		return strings.Contains(u.Path, "/itm/") || strings.Contains(u.Path, "/p/")
	case "Cashify": // "/sell-" pages show what Cashify pays, not what it charges
		return strings.HasPrefix(u.Path, "/buy-")
	}
	return true
}

// ---------- Cashify has no search, so work out which page to open ----------

var cashifyKinds = []struct {
	words   *regexp.Regexp
	path    string
	byBrand bool
}{
	{re(`\b(?:buds|airpods|earbuds?|earphones?|headphones?|speakers?|tws|w[hf] ?\d{3,4}\w*)\b`), "buy-refurbished-audio-devices", false},
	{re(`\bwatch\b`), "buy-refurbished-smart-watches", false},
	{re(`\b(?:ipad|tab|tablet|pad)\b`), "buy-refurbished-tablets", false},
	{re(`\b(?:macbook|laptop|thinkpad|ideapad|latitude|inspiron|pavilion|vivobook|chromebook)\b`), "buy-refurbished-laptops", true},
	{re(`\b(?:playstation|ps4|ps5|xbox|nintendo)\b`), "buy-refurbished-gaming-consoles", false},
	{re(`\b(?:camera|dslr|eos|mirrorless)\b`), "buy-refurbished-dslr-cameras", false},
	{re(`\b(?:kindle|echo dot|fire tv)\b`), "buy-refurbished-amazon-devices", false},
	{re(`\b(?:iphone|galaxy|pixel|redmi|oneplus|realme|oppo|vivo|poco|moto\w*|iqoo|phone|mobile)\b`), "buy-refurbished-mobile-phones", true},
}

var cashifyBrands = []struct {
	words *regexp.Regexp
	name  string
}{
	{re(`\b(?:apple|iphone|ipad|macbook|airpods)\b`), "apple"},
	{re(`\b(?:samsung|galaxy)\b`), "samsung"},
	{re(`\b(?:google|pixel)\b`), "google"},
	{re(`\b(?:xiaomi|redmi)\b`), "xiaomi"},
	{re(`\boneplus\b`), "oneplus"},
	{re(`\boppo\b`), "oppo"},
	{re(`\bvivo\b`), "vivo"},
	{re(`\bpoco\b`), "poco"},
	{re(`\b(?:motorola|moto\w*)\b`), "motorola"},
	{re(`\brealme\b`), "realme"},
	{re(`\bdell\b`), "dell"},
	{re(`\blenovo\b`), "lenovo"},
	{re(`\bhp\b`), "hp"},
	{re(`\bacer\b`), "acer"},
	{re(`\basus\b`), "asus"},
}

// cashifyPages gives the model's own page, then the list it should be on.
func cashifyPages(item string) []string {
	const base = "https://www.cashify.in/"
	name := capacityRe.ReplaceAllString(item, " ")
	words := spaced(name)
	for _, k := range cashifyKinds {
		if !k.words.MatchString(words) {
			continue
		}
		brand := ""
		for _, b := range cashifyBrands {
			if b.words.MatchString(words) {
				brand = b.name
				break
			}
		}
		full := slug(name)
		if brand != "" && !strings.HasPrefix(full, brand) {
			full = brand + "-" + full // "iPhone 13" is listed as "apple-iphone-13"
		}
		list := base + k.path
		if k.byBrand && brand != "" {
			if brand == "hp" {
				brand = "hp-compaq"
			}
			list += "/" + brand
		}
		return []string{base + k.path + "/renewed-" + full, list}
	}
	return []string{base + "buy-refurbished-gadgets/all-gadgets"}
}

// ---------- reading the pages ----------

type listing struct {
	title, url string
	price      float64
}

var (
	hiddenRe      = regexp.MustCompile(`(?is)<script\b.*?</script>|<style\b.*?</style>|<noscript\b.*?</noscript>|<svg\b.*?</svg>|<!--.*?-->`)
	linkTagRe     = regexp.MustCompile(`(?is)<a\b[^>]*>`)
	h2Re          = regexp.MustCompile(`(?is)<h2\b[^>]*>(.*?)</h2>`)
	markedTitleRe = regexp.MustCompile(`(?is)(?:data-aut-id="itemTitle"|role="heading")[^>]*>(.*?)</(?:span|div|h3|a)>`)
	titleRes      = []*regexp.Regexp{ // most trustworthy first
		regexp.MustCompile(`(?is)class="[^"]*title[^"]*"[^>]*>(.*?)</(?:span|div|h3|a)>`),
		regexp.MustCompile(`(?is)<h3\b[^>]*>(.*?)</h3>`),
		regexp.MustCompile(`(?is)<img\b[^>]*?\balt="([^"]{8,})"`),
		regexp.MustCompile(`(?is)\b(?:aria-label|title)="([^"]{8,})"`),
	}
	cashifyNameRe = re(`-\s*(?:refurbished|unboxed)$`)
)

// visibleText turns HTML into the lines a person would see.
func visibleText(h string) string {
	var lines []string
	for _, l := range strings.Split(html.UnescapeString(tagRe.ReplaceAllString(h, "\n")), "\n") {
		// Only ordinary spaces: some countries write 1 299 with a special one.
		l = strings.Join(strings.FieldsFunc(l, func(r rune) bool { return r == ' ' || r == '\t' || r == '\r' }), " ")
		if l != "" {
			lines = append(lines, l)
		}
	}
	return strings.Join(lines, "\n")
}

// firstPrice is the price a card leads with; for a range, the middle.
func firstPrice(text string, reg region) float64 {
	p := findPrices(text, reg)
	switch {
	case len(p) == 0:
		return 0
	case len(p) > 1 && p[1].upper:
		return (p[0].value + p[1].value) / 2
	}
	return p[0].value
}

func clip(s string, n int) string {
	if len(s) > n {
		return strings.ToValidUTF8(s[:n], "")
	}
	return s
}

type cardStart struct {
	id, href string
	at       int
}

// cardStarts finds where each listing begins: at the site's own box marker if
// it has one, else at the listing's first link, which changes far less often
// than the page design does.
func cardStarts(page string, s site) (cards []cardStart) {
	last := ""
	add := func(id, href string, at int) {
		if id != last {
			last = id
			cards = append(cards, cardStart{id, href, at})
		}
	}
	if s.box != nil {
		for _, m := range s.box.FindAllStringSubmatchIndex(page, -1) {
			id := page[m[2]:m[3]]
			add(id, "/dp/"+id, max(0, strings.LastIndexByte(page[:m[0]], '<')))
		}
		if len(cards) > 0 {
			return
		}
	}
	for _, m := range linkTagRe.FindAllStringIndex(page, -1) {
		href := hrefRe.FindStringSubmatch(page[m[0]:m[1]])
		if href == nil {
			continue
		}
		if id := s.product.FindStringSubmatch(href[1]); id != nil {
			add(id[1], html.UnescapeString(href[1]), m[0])
		}
	}
	return
}

// cardTitle reads a listing's name. A title the shop has marked as such wins.
// Otherwise it is the heading; some shops put the brand and the model in two
// headings side by side, so neighbours are joined. A heading further off
// belongs to the page, not the listing.
func cardTitle(part string) string {
	if m := markedTitleRe.FindStringSubmatch(part); m != nil {
		if title := plain(m[1]); len(title) >= 6 {
			return title
		}
	}
	var heads []string
	end := 0
	for i, m := range h2Re.FindAllStringSubmatchIndex(part, 3) {
		if i > 0 && m[0]-end > 600 {
			break
		}
		heads, end = append(heads, plain(part[m[2]:m[3]])), m[1]
	}
	if title := strings.Join(heads, " "); len(title) >= 6 {
		return title
	}
	for _, r := range titleRes {
		if m := r.FindStringSubmatch(part); m != nil {
			if title := plain(m[1]); len(title) >= 6 {
				return title
			}
		}
	}
	return ""
}

func parseCards(page, pageURL string, s site, reg region) []listing {
	page = hiddenRe.ReplaceAllString(page, " ")
	base, err := url.Parse(pageURL)
	if err != nil {
		return nil
	}
	cards := cardStarts(page, s)
	var out []listing
	done := map[string]bool{}
	for i, c := range cards {
		end := min(len(page), c.at+40_000)
		if i+1 < len(cards) {
			end = min(end, cards[i+1].at)
		}
		part := page[c.at:end]
		ref, err := url.Parse(c.href)
		if err != nil || done[c.id] {
			continue
		}
		u := base.ResolveReference(ref)
		u.RawQuery, u.Fragment = "", "" // drop tracking codes
		text := visibleText(part)
		// Without a main offer, the only price on an Amazon card is from
		// "other sellers", which is often a used one.
		if s.name == "Amazon" && strings.Contains(text, "No featured offers") {
			continue
		}
		title := cardTitle(part)
		if title == "" {
			title = strings.ReplaceAll(clip(text, 200), "\n", " ")
		}
		if price := firstPrice(clip(text, 1500), reg); price > 0 && webURL(u.String()) != "" {
			done[c.id] = true
			out = append(out, listing{title, u.String(), price})
		}
	}
	return out
}

// parseCashify reads by product names, which all end "- Refurbished" or
// "- Unboxed", because its cards often have no links.
func parseCashify(page, pageURL string, reg region) []listing {
	lines := strings.Split(visibleText(hiddenRe.ReplaceAllString(page, " ")), "\n")
	var out []listing
	seen := map[string]bool{}
	for i, name := range lines {
		if !cashifyNameRe.MatchString(name) || strings.Contains(name, " + ") || seen[name] {
			continue
		}
		end := i + 1
		for end < len(lines) && end < i+16 && !cashifyNameRe.MatchString(lines[end]) && !strings.Contains(lines[end], " + ") {
			end++
		}
		if price := firstPrice(strings.Join(lines[i+1:end], "\n"), reg); price > 0 {
			seen[name] = true
			out = append(out, listing{name, pageURL, price})
		}
	}
	return out
}

// structuredData collects the product offers many shops publish for machines.
func structuredData(page string) []pageOffer {
	var found []pageOffer
	for _, m := range ldRe.FindAllStringSubmatch(page, -1) {
		var v any
		if json.Unmarshal([]byte(m[1]), &v) == nil {
			walkLD(v, 0, &found)
		}
	}
	return found
}

// read gets the listings from one of this site's pages.
func (s site) read(page, pageURL string, reg region) []listing {
	var out []listing
	if s.name == "Cashify" {
		out = parseCashify(page, pageURL, reg)
	} else {
		out = parseCards(page, pageURL, s, reg)
	}
	if len(out) > 0 {
		return out
	}
	for _, o := range structuredData(page) {
		if o.price > 0 && strings.EqualFold(o.currency, reg.currency) {
			u := webURL(o.url)
			if u == "" {
				u = pageURL
			}
			out = append(out, listing{o.name, u, o.price})
		}
	}
	return out
}

// Price reading: picks real item prices out of listing text and throws away
// discounts, EMIs, list prices, accessories and other models.
package main

import (
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

type region struct {
	code, name, currency string
	ddg, lang            string   // search region and Accept-Language
	dollar               []string // letters allowed in front of "$"
	amazon, ebay         string
}

var regions = map[string]region{
	"IN": {"IN", "India", "INR", "in-en", "en-IN", nil, "www.amazon.in", ""},
	"US": {"US", "United States", "USD", "us-en", "en-US", []string{"", "US"}, "www.amazon.com", "www.ebay.com"},
	"GB": {"GB", "United Kingdom", "GBP", "uk-en", "en-GB", nil, "www.amazon.co.uk", "www.ebay.co.uk"},
	"CA": {"CA", "Canada", "CAD", "ca-en", "en-CA", []string{"", "C", "CA"}, "www.amazon.ca", "www.ebay.ca"},
	"AU": {"AU", "Australia", "AUD", "au-en", "en-AU", []string{"", "A", "AU"}, "www.amazon.com.au", "www.ebay.com.au"},
	"DE": {"DE", "Germany", "EUR", "de-de", "de-DE", nil, "www.amazon.de", "www.ebay.de"},
	"FR": {"FR", "France", "EUR", "fr-fr", "fr-FR", nil, "www.amazon.fr", "www.ebay.fr"},
	"ES": {"ES", "Spain", "EUR", "es-es", "es-ES", nil, "www.amazon.es", "www.ebay.es"},
	"IT": {"IT", "Italy", "EUR", "it-it", "it-IT", nil, "www.amazon.it", "www.ebay.it"},
	"NL": {"NL", "Netherlands", "EUR", "nl-nl", "nl-NL", nil, "www.amazon.nl", "www.ebay.nl"},
	"IE": {"IE", "Ireland", "EUR", "ie-en", "en-IE", nil, "www.amazon.ie", "www.ebay.ie"},
}

// ---------- amounts ----------

const amount = `(\d{1,3}(?:(?:,\d{2})*,\d{3}|(?:\.\d{3})+|(?:[\x{00a0}\x{202f}]\d{3})+)|\d+)((?:[.,]\d{1,2})?)(\s?(?:lakhs?|lacs?|crores?)\b|k\b)?`

type currencyRe struct{ before, after *regexp.Regexp } // symbol before or after the number

func re(s string) *regexp.Regexp { return regexp.MustCompile("(?i)" + s) }

var (
	dollarRe   = re(`(?:\b([a-z]{1,3}))?\$\s?` + amount)
	currencies = map[string]currencyRe{
		"INR": {re(`(?:₹|\bRs\.?|\bINR)\s*` + amount), re(`\b` + amount + `\s?INR\b`)},
		"USD": {re(`\bUSD\s?` + amount), nil},
		"CAD": {re(`\bCAD\s?` + amount), nil},
		"AUD": {re(`\bAUD\s?` + amount), nil},
		"GBP": {re(`(?:£|\bGBP)\s?` + amount), nil},
		"EUR": {re(`(?:€|\bEUR)\s?` + amount), re(amount + `\s?(?:€|EUR\b)`)},
	}

	// Words just before an amount that show it is not the selling price.
	notPriceBefore  = re(`(?:\bsav(?:e[sd]?|ings?)\b[^₹$£€\d.]{0,25}|\badditional|\bextra|\bflat|\bcashback(?: of)?|\bdiscount(?: of)?|\boff\b|\bemi\b(?: starting)?(?: from| at)?|\bdelivery(?: charges?)?|\bshipping(?: fee| charges?)?|\bfee(?: of)?|\bwarranty(?: at)?|\bunder|\bbelow|\bless than|\bup ?to|\bby|\bcoupon(?: of)?|\bvoucher|\bexchange(?: value| bonus)?(?: of)?(?: up ?to)?|\bincrease of|\bdecrease of|\bwas|\+)\s*[:\-(]*\s*$`)
	listPriceBefore = re(`(?:\bmrp\b|m\.r\.p|\blaunch(?:ed)?\b|\boriginal(?:ly)?\b|\bretail price\b)[^₹$£€\d]{0,30}(?:\d+ ?[gt]b[^₹$£€\d]{0,8})?$`)
	notPriceAfter   = re(`^\s*(?:/-)?\s*(?:off\b|discount|cashback|saving|price (?:cut|drop)|cheaper\b|/ ?mo|per month|a month|p\.m\b|emi\b|extra\b|instant|shipping|delivery (?:charge|fee))`)
)

type priceHit struct {
	value float64
	label string // the text in front of the price, used to spot other models
	upper bool   // the top end of a range such as "₹28,000–₹34,000"
}

var (
	rangeRe   = re(`^\s*(?:-|–|—|to)\s*$`)
	percentRe = re(`(\d{1,2})\s?%`)
)

func parseAmount(whole, frac, unit string) float64 {
	digits := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, whole)
	v, err := strconv.ParseFloat(digits, 64)
	if err != nil {
		return 0
	}
	if len(frac) > 1 {
		if f, err := strconv.ParseFloat("0."+frac[1:], 64); err == nil {
			v += f
		}
	}
	switch u := strings.ToLower(strings.TrimSpace(unit)); {
	case u == "k":
		v *= 1e3
	case strings.HasPrefix(u, "la"):
		v *= 1e5
	case strings.HasPrefix(u, "cr"):
		v *= 1e7
	}
	return v
}

func findPrices(text string, reg region) []priceHit {
	type match struct {
		start, end int
		value      float64
	}
	var all []match
	group := func(m []int, i int) string {
		if m[2*i] < 0 {
			return ""
		}
		return text[m[2*i]:m[2*i+1]]
	}
	add := func(r *regexp.Regexp) {
		if r == nil {
			return
		}
		for _, m := range r.FindAllStringSubmatchIndex(text, -1) {
			all = append(all, match{m[0], m[1], parseAmount(group(m, 1), group(m, 2), group(m, 3))})
		}
	}
	c := currencies[reg.currency]
	add(c.before)
	add(c.after)
	if reg.dollar != nil {
		for _, m := range dollarRe.FindAllStringSubmatchIndex(text, -1) {
			if slices.Contains(reg.dollar, strings.ToUpper(group(m, 1))) {
				all = append(all, match{m[0], m[1], parseAmount(group(m, 2), group(m, 3), group(m, 4))})
			}
		}
	}
	slices.SortFunc(all, func(a, b match) int { return a.start - b.start })

	// A price that another one undercuts by the advertised percentage is the
	// crossed-out list price, as in "₹36,299 ₹61,667 41% OFF".
	var percents []float64
	for _, m := range percentRe.FindAllStringSubmatch(text, -1) {
		if p, _ := strconv.ParseFloat(m[1], 64); p >= 10 {
			percents = append(percents, p)
		}
	}
	listPrice := func(v float64) bool {
		return slices.ContainsFunc(percents, func(p float64) bool {
			return slices.ContainsFunc(all, func(o match) bool { return o.value < v && math.Abs(v*(1-p/100)-o.value) <= v*0.015 })
		})
	}

	var out []priceHit
	last, dropped := 0, false
	for _, m := range all {
		if m.start < last {
			continue
		}
		label := text[last:m.start]
		ranged := last > 0 && rangeRe.MatchString(label)
		last = m.end
		if i := strings.LastIndexAny(label, "\n|•"); i >= 0 {
			label = label[i+1:]
		}
		if len(label) > 90 {
			label = label[len(label)-90:]
		}
		before := text[max(0, m.start-45):m.start]
		// The second half of a rejected range is rejected too.
		if m.value <= 0 || (ranged && dropped) || listPrice(m.value) || notPriceBefore.MatchString(before) ||
			listPriceBefore.MatchString(before) || notPriceAfter.MatchString(text[m.end:]) {
			dropped = true
			continue
		}
		dropped = false
		out = append(out, priceHit{m.value, strings.ToValidUTF8(label, ""), ranged})
	}
	return out
}

// ---------- is it the right item? ----------

type query struct {
	words    []string // ordinary words
	models   []string // words with digits, such as "13" or "wh1000xm4"
	prev     map[string]string
	capacity string // "128gb"
	all      map[string]bool
}

var (
	capacityRe = re(`\b(\d+)\s?(gb|tb)\b`)
	unitsRe    = re(`\b\d+(?:\.\d+)?\s?(?:gb|tb|mah|hz|mm|cm|inch|mp|w)\b`)
	nonWord    = regexp.MustCompile(`[^\p{L}\p{N}]+`)
	decimalRe  = regexp.MustCompile(`^\d+\.\d+$`)
)

var fillerWords = set("a an the of for with and my old used new second hand refurbished price buy")
var variantWords = set("pro max mini plus ultra lite se fe neo")
var accessoryWords = set("case cover protector tempered glass skin charger cable adapter adaptor strap band stand holder mount earpads cushion cushions replacement spare parts repair pouch sleeve dummy compatible guard film sticker wallet dock lens")

func set(s string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(s) {
		m[w] = true
	}
	return m
}

func spaced(s string) string {
	return " " + strings.TrimSpace(nonWord.ReplaceAllString(strings.ToLower(s), " ")) + " "
}
func squash(s string) string         { return nonWord.ReplaceAllString(strings.ToLower(s), "") }
func hasDigit(s string) bool         { return strings.ContainsAny(s, "0123456789") }
func hasLetter(s string) bool        { return strings.IndexFunc(s, func(r rune) bool { return r > '9' }) >= 0 }
func isDigitAt(s string, i int) bool { return i < len(s) && s[i] >= '0' && s[i] <= '9' }

func parseQuery(item string) query {
	q := query{prev: map[string]string{}, all: map[string]bool{}}
	item = strings.ToLower(item)
	if m := capacityRe.FindStringSubmatch(item); m != nil {
		q.capacity = m[1] + m[2]
		item = capacityRe.ReplaceAllString(item, " ")
	}
	prev := ""
	for _, field := range strings.Fields(item) {
		parts := []string{field}
		if !hasDigit(field) {
			parts = strings.Fields(nonWord.ReplaceAllString(field, " "))
		}
		for _, p := range parts {
			if d := strings.Trim(p, "()[],"); decimalRe.MatchString(d) {
				p = d
			} else {
				p = squash(p) // "wh-1000xm4" becomes "wh1000xm4"
			}
			if p == "" {
				continue
			}
			q.all[p] = true
			for _, w := range strings.Fields(spaced(field)) {
				q.all[w] = true
			}
			switch {
			case hasDigit(p):
				q.models = append(q.models, p)
				q.prev[p] = prev
			case !fillerWords[p]:
				if len(p) > 3 {
					p = strings.TrimSuffix(p, "s")
				}
				q.words = append(q.words, p)
			}
			prev = p
		}
	}
	return q
}

func isAlnum(b byte) bool { return b >= 'a' && b <= 'z' || b >= '0' && b <= '9' }

// containsToken finds a model name such as "wh1000xm4" in lower-case text,
// also when written "WH-1000XM4" or "wh 1000 xm4", as a whole word that does
// not run on into another digit.
func containsToken(s, tok string) bool {
	for i := 0; i < len(s); i++ {
		if i > 0 && isAlnum(s[i-1]) {
			continue
		}
		j, k := i, 0
		for j < len(s) && k < len(tok) {
			if s[j] == tok[k] {
				j, k = j+1, k+1
			} else if k > 0 && strings.IndexByte(" -_/", s[j]) >= 0 && j+1 < len(s) && s[j+1] == tok[k] {
				j++
			} else {
				break
			}
		}
		if k == len(tok) && !isDigitAt(s, j) {
			return true
		}
	}
	return false
}

// numbersAfter returns the numbers that follow stem, as in "xm3" or "s22".
func numbersAfter(s, stem string) []string {
	sep := ""
	if len(stem) >= 3 {
		sep = `[ \-_/]?`
	}
	chars := strings.Split(stem, "")
	for i := range chars {
		chars[i] = regexp.QuoteMeta(chars[i])
	}
	var out []string
	for _, m := range regexp.MustCompile(`(?:^|[^a-z0-9'])`+strings.Join(chars, sep)+sep+`(\d+)`).FindAllStringSubmatch(s, -1) {
		out = append(out, m[1])
	}
	return out
}

// hasNumber finds "2" also when written "2nd".
func hasNumber(sp, n string) bool {
	for _, end := range []string{" ", "st ", "nd ", "rd ", "th "} {
		if strings.Contains(sp, " "+n+end) {
			return true
		}
	}
	return false
}

// relevant reports whether the text names the item being looked for.
func relevant(q query, text string) bool {
	sp, sq, low := spaced(text), squash(text), strings.ToLower(text)
	for _, m := range q.models {
		switch {
		case hasLetter(m):
			if !containsToken(low, m) {
				return false
			}
		case decimalRe.MatchString(m):
			if !containsToken(low, m) {
				return false
			}
		case !hasNumber(sp, m) && (q.prev[m] == "" || !containsToken(low, q.prev[m]+m)):
			return false
		}
	}
	found := 0
	for _, w := range q.words {
		if strings.Contains(sp, " "+w) || (len(w) >= 5 && strings.Contains(sq, w)) {
			found++
		} else if variantWords[w] {
			return false
		}
	}
	return found >= (len(q.words)*3+4)/5 && len(q.words)+len(q.models) > 0
}

// otherModel reports text about a sibling, like "iPhone 14" or "XM3".
func otherModel(q query, text string) bool {
	low := strings.ToLower(unitsRe.ReplaceAllString(text, " | "))
	for _, m := range q.models {
		stem, number := strings.TrimRight(m, "0123456789"), ""
		switch {
		case hasLetter(m):
			if number = m[len(stem):]; number == "" { // such as "5g"
				continue
			}
		case q.prev[m] != "" && !decimalRe.MatchString(m):
			stem, number = q.prev[m], m
		default:
			continue
		}
		if found := numbersAfter(low, stem); len(found) > 0 && !slices.Contains(found, number) {
			return true
		}
	}
	return false
}

// otherVariant reports "13 Pro" when the search was for plain "13".
func otherVariant(q query, text string) bool {
	anchor := ""
	if len(q.models) > 0 {
		anchor = q.models[len(q.models)-1]
	} else if len(q.words) > 0 {
		anchor = q.words[len(q.words)-1]
	}
	words := strings.Fields(spaced(text))
	for i, w := range words {
		joined := w
		if i > 0 {
			joined = words[i-1] + w
		}
		if w != anchor && !strings.HasSuffix(joined, anchor) {
			continue
		}
		for j := i + 1; j < len(words) && variantWords[words[j]]; j++ {
			if !q.all[words[j]] {
				return true
			}
		}
	}
	return false
}

func otherCapacity(q query, text string) bool {
	if q.capacity == "" {
		return false
	}
	found := capacityRe.FindAllStringSubmatch(text, -1)
	return len(found) > 0 && !slices.ContainsFunc(found, func(f []string) bool { return strings.ToLower(f[1]+f[2]) == q.capacity })
}

// What follows "with" or "+" is something extra in the box, not the item sold.
var (
	extrasRe     = re(`\s(?:with|includes|including|incl\.?)\s|\+`)
	batteryForRe = re(`\b(?:battery (?:for|pack)|only box|box only|empty box|for parts)\b`)
)

func accessory(q query, title string) bool {
	if batteryForRe.MatchString(title) && !q.all["battery"] {
		return true
	}
	if at := extrasRe.FindStringIndex(title); at != nil {
		title = title[:at[0]]
	}
	for _, w := range strings.Fields(spaced(title)) {
		if accessoryWords[w] && !q.all[w] {
			return true
		}
	}
	return false
}

func wrongItem(q query, text string) bool {
	return otherModel(q, text) || otherVariant(q, text) || otherCapacity(q, text)
}

// ---------- condition ----------

type condition int

const (
	condNew condition = iota
	condUsed
	condRefurb
)

var (
	refurbRe   = re(`refurb|renewed|certified pre[- ]?owned|open[- ]?box|unboxed`)
	usedRe     = re(`second[- ]?hand|pre[- ]?owned|\bused (?:mobile|phone|laptop|item|product|camera|console|for sale)|buy used|condition:? ?used|\bolx\b|\bquikr\b`)
	usedHeadRe = re(`\bused\b`)
	newsRe     = re(`\blaunch`)
	tradeInRe  = re(`\bsell (?:your|old|used)|sell-old|/sell/|\brent(?:al)?\b`)
)

// fits reports whether a listing belongs in the column for this condition.
func fits(c condition, head, body string) bool {
	refurb := refurbRe.MatchString(head)
	used := usedRe.MatchString(head) || usedHeadRe.MatchString(head)
	switch c {
	case condNew:
		return !refurb && !used
	case condUsed:
		return !refurb && (used || usedRe.MatchString(body))
	default:
		return refurb || refurbRe.MatchString(body)
	}
}

// ---------- summary ----------

type offer struct {
	Price float64 `json:"price"`
	URL   string  `json:"url"`
	Host  string  `json:"host"`
	Title string  `json:"title"`
}

func median(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	s := slices.Clone(v)
	slices.Sort(s)
	if n := len(s); n%2 == 0 {
		return (s[n/2-1] + s[n/2]) / 2
	}
	return s[len(s)/2]
}

func pricesOf(o []offer) []float64 {
	v := make([]float64, len(o))
	for i := range o {
		v[i] = o[i].Price
	}
	return v
}

// summarise drops outliers. newPrice, when known, caps used and refurbished
// prices and removes tiny amounts that are really accessories.
func summarise(offers []offer, newPrice float64) (kept []offer, typical, low, high float64, confidence string) {
	for _, o := range offers {
		if newPrice == 0 || (o.Price <= newPrice*1.02 && o.Price >= newPrice*0.1) {
			kept = append(kept, o)
		}
	}
	if m := median(pricesOf(kept)); len(kept) >= 3 {
		kept = slices.DeleteFunc(kept, func(o offer) bool { return o.Price < m*0.5 || o.Price > m*1.9 })
	}
	if len(kept) == 0 {
		return nil, 0, 0, 0, ""
	}
	v := pricesOf(kept)
	typical, low, high = median(v), slices.Min(v), slices.Max(v)
	if typical >= 100 {
		typical = math.Round(typical)
	}
	// How far apart the middle half of the listings is.
	slices.Sort(v)
	spread := v[len(v)*3/4] / v[len(v)/4]
	switch {
	case len(v) >= 5 && spread <= 1.35:
		confidence = "good"
	case len(v) >= 3 && spread <= 1.75:
		confidence = "fair"
	default:
		confidence = "rough"
	}
	return
}

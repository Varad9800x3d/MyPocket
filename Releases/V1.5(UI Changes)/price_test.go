package main

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestFindPrices(t *testing.T) {
	cases := []struct {
		reg, text string
		want      []float64
	}{
		{"IN", "₹ 26,999 ₹ 69,900", []float64{26999, 69900}},
		{"IN", "Easy EMI starting from ₹831 /month", nil},
		{"IN", "The price has increased by ₹163 in one month", nil},
		{"IN", "MRP: ₹29,990", nil},
		{"IN", "Original launch price (128GB): ₹59,900", nil},
		{"IN", "Original price was: ₹29,990.00.Current price is: ₹18,990.00.", []float64{18990}},
		{"IN", "launched in India for ₹29,990 (~$410)", nil},
		{"IN", "usually Rs 22,990, now getting a Rs 3,000 price cut", []float64{22990}},
		{"IN", "Combo Price -53%₹28,928 (₹27,599 + ₹1,329) Extra ₹70 combo savings", []float64{28928, 27599}},
		{"IN", "₹1,200 off. Best headphones under Rs 10,000", nil},
		{"IN", "₹1.2 lakh, Rs 20500/- or INR 29,990 or 15999 INR", []float64{120000, 20500, 29990, 15999}},
		{"IN", "iPhone 15 Pro ₹1,29,900", []float64{129900}},
		{"IN", "4 years 5000 mAh, $410", nil},
		{"IN", "Limited offer ₹36,299₹61,66741% OFF You save ₹25,368", []float64{36299}},
		{"IN", "₹ 26,999 ₹ 69,900 You save ₹42,901 (61% OFF)", []float64{26999}},
		{"IN", "Regular price: Rs 22,990, sale price: Rs 19,990 (13% discount)", []float64{19990}},
		{"IN", "You are saving anywhere between ₹20,000 to ₹30,000", nil},
		{"IN", "it'll cost an additional Rs 10,000", nil},
		{"US", "$499.99 or US$450, C$600, HK$900", []float64{499.99, 450}},
		{"CA", "C$600 and CAD 620", []float64{600, 620}},
		{"DE", "1.299,50 € oder € 399, EUR 1.100", []float64{1299.5, 399, 1100}},
		{"FR", "1\u202f299 €", []float64{1299}},
		{"GB", "£249 was £329", []float64{249}},
	}
	for _, c := range cases {
		var got []float64
		for _, p := range findPrices(c.text, regions[c.reg]) {
			got = append(got, p.value)
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s %q: got %v, want %v", c.reg, c.text, got, c.want)
		}
	}
}

func TestRightItem(t *testing.T) {
	cases := []struct {
		item, title string
		want        bool
	}{
		{"iPhone 13", "Apple iPhone 13 128GB (Refurbished)", true},
		{"iPhone 13", "Apple iPhone13 (Renewed)", true},
		{"iPhone 13", "Apple iPhone 14 128GB, runs iOS 13", false},
		{"iPhone 13", "Apple iPhone 13 Pro Max 128GB", false},
		{"iPhone 13", "iPhone 13 mini refurbished", false},
		{"iPhone 13 Pro", "Apple iPhone 13 128GB", false},
		{"iPhone 13 Pro", "Apple iPhone 13 Pro 128GB", true},
		{"iPhone 13 Pro", "Apple iPhone 13 Pro Max", false},
		{"iPhone 13 128GB", "Apple iPhone 13 256GB", false},
		{"Sony WH-1000XM4", "SONY WH1000XM4/BMIN Bluetooth", true},
		{"Sony WH-1000XM4", "Sony WH-1000XM4 price in India", true},
		{"Sony WH-1000XM4", "Sony WF-1000XM4 True Wireless Earbuds", false},
		{"Sony WH-1000XM4", "Sony WH-1000XM3 headphones", false},
		{"Sony WH-1000XM4", "Earpads cushion for Sony WH-1000XM4", false},
		{"Sony WH-1000XM4", "Sony WH-1000XM4 2020 edition, 30 hour battery", true},
		{"iPhone 13", "iPhone 13 2021 model", true},
		{"iPhone 13", "iPhone 130 toy", false},
		{"Galaxy S23", "Samsung Galaxy S23 5G 128GB", true},
		{"Galaxy S23", "Samsung Galaxy S22", false},
		{"Galaxy S23", "Samsung Galaxy S23 Ultra", false},
		{"Redmi Note 12", "Redmi Note 13", false},
		{"iPhone 13", "Used iPhone 13 with box and charger", true},
		{"iPhone 13", "iPhone 13 battery health 90%", true},
		{"iPhone 13", "Apple iPhone 13 - Refurbished + Compatible 20W Charging Adaptor", true},
		{"iPhone 13", "Battery for iPhone 13", false},
		{"iPhone 13", "Silicone case with stand for iPhone 13", false},
		{"LG 1.5 ton AC", "LG 1.5 Ton 3 Star Split AC", true},
		{"LG 1.5 ton AC", "LG 2 Ton Split AC", false},
		{"AirPods Pro 2", "Apple AirPods Pro (2nd Gen) with MagSafe case", true},
		{"PlayStation 5", "Sony PlayStation 4 console", false},
		{"cricket bat", "SS Kashmir Willow Cricket Bat", true},
		{"cricket bat", "Cricket ball pack", false},
		{"comic books", "Old comic book lot", true},
	}
	for _, c := range cases {
		q := parseQuery(c.item)
		got := relevant(q, c.title) && !wrongItem(q, c.title) && !accessory(q, c.title)
		if got != c.want {
			t.Errorf("item %q, title %q: got %v, want %v", c.item, c.title, got, c.want)
		}
	}
}

func TestLabelledSibling(t *testing.T) {
	if !otherModel(parseQuery("Galaxy S23"), "Galaxy S22 –") || !otherModel(parseQuery("Sony WH-1000XM4"), "WH-1000XM3 for") {
		t.Fatal("sibling model not noticed")
	}
	if otherModel(parseQuery("Sony WH-1000XM4"), "WH-1000XM4 2020 at") || otherModel(parseQuery("Galaxy S23"), "it's 5 star rated") {
		t.Fatal("false alarm")
	}
}

// A price list that names several models must only give up the wanted one.
func TestMixedList(t *testing.T) {
	c := &collector{q: parseQuery("iPhone 13"), reg: regions["IN"], cond: condRefurb, seen: map[string]bool{}}
	c.add(hit{"Refurbished iPhone 13 price list", "https://shop.example/iphone-13",
		"• iPhone 13 Pro Max – ₹40,999 • iPhone 13 Pro – ₹39,999 • iPhone 13 (128GB) – ₹26,999–₹27,999 • iPhone 13 mini – ₹25,999 • iPhone 14 – ₹35,000–₹40,000"})
	if len(c.offers) != 1 || c.offers[0].Price != 27499 {
		t.Fatalf("got %+v", c.offers)
	}
}

func TestConditionColumns(t *testing.T) {
	cases := []struct {
		head             string
		new, used, refur bool
	}{
		{"Sony WH-1000XM4 price in India shop.example /sony", true, false, false},
		{"Second hand Sony WH-1000XM4 olx.in /item", false, true, false},
		{"Used Sony WH-1000XM4 shop.example /x", false, true, false},
		{"Certified Pre-Owned Sony shop.example /x", false, false, true},
		{"Sony WH-1000XM4 Unboxed shop.example /x", false, false, true},
	}
	for _, c := range cases {
		got := []bool{fits(condNew, c.head, ""), fits(condUsed, c.head, ""), fits(condRefurb, c.head, "")}
		if !slices.Equal(got, []bool{c.new, c.used, c.refur}) {
			t.Errorf("%q: got %v", c.head, got)
		}
	}
}

func TestSummarise(t *testing.T) {
	o := func(p float64, h string) offer { return offer{Price: p, Host: h} }
	kept, typical, low, high, conf := summarise([]offer{o(12000, "a"), o(13000, "b"), o(14000, "c"), o(99, "d"), o(69900, "e"), o(13500, "f")}, 23000)
	if len(kept) != 4 || typical != 13250 || low != 12000 || high != 14000 || conf != "fair" {
		t.Fatal(kept, typical, low, high, conf)
	}
	// Many listings from one marketplace that agree are good evidence.
	for want, prices := range map[string][]float64{"good": {100, 102, 103, 105, 108}, "fair": {100, 120, 150}, "rough": {100, 180}} {
		var in []offer
		for _, p := range prices {
			in = append(in, o(p, "amazon.in"))
		}
		if _, _, _, _, got := summarise(in, 0); got != want {
			t.Error(prices, "got", got, "want", want)
		}
	}
}

func TestNetworkGuard(t *testing.T) {
	for _, a := range []string{"127.0.0.1:80", "192.168.1.1:80", "10.0.0.5:443", "169.254.169.254:80", "[::1]:80", "0.0.0.0:80"} {
		if publicOnly("tcp", a, nil) == nil {
			t.Error("allowed", a)
		}
	}
	if err := publicOnly("tcp", "93.184.216.34:443", nil); err != nil {
		t.Error(err)
	}
}

func ddgPage(results ...hit) string {
	var b strings.Builder
	for _, r := range results {
		fmt.Fprintf(&b, `<div class="result results_links web-result"><h2 class="result__title">
<a rel="nofollow" class="result__a" href="//duckduckgo.com/l/?uddg=%s&amp;rut=abc">%s</a></h2>
<a class="result__snippet" href="#">%s</a></div>`, url.QueryEscape(r.url), html.EscapeString(r.title), html.EscapeString(r.snippet))
	}
	return "<html><body>" + b.String() + "</body></html>"
}

func TestParsing(t *testing.T) {
	got := parseResults(ddgPage(hit{"A & B", "https://shop.example/a?x=1&y=2", "Rs 500 <today>"}), ddgLinkRe, ddgSnipRe)
	want := hit{"A & B", "https://shop.example/a?x=1&y=2", "Rs 500 <today>"}
	if len(got) != 1 || got[0] != want {
		t.Fatalf("ddg: %+v", got)
	}
	bing := `<li class="b_algo"><h2><a href="https://www.bing.com/ck/a?!&amp;u=a1aHR0cHM6Ly9zaG9wLmV4YW1wbGUvYg&amp;ntb=1">Item <strong>B</strong></a></h2><div><p class="b_lineclamp2">₹900</p></div></li>`
	got = parseResults(bing, bingLinkRe, bingSnipRe)
	if len(got) != 1 || got[0] != (hit{"Item B", "https://shop.example/b", "₹900"}) {
		t.Fatalf("bing: %+v", got)
	}
	if realURL("javascript:alert(1)") != "" || realURL("//duckduckgo.com/y.js?ad=1") != "" {
		t.Fatal("unsafe or advert link kept")
	}
}

// reroute sends every shop address to the test server, noting the real host.
type reroute struct{ to string }

func (r reroute) RoundTrip(req *http.Request) (*http.Response, error) {
	c := req.Clone(req.Context())
	c.Header.Set("X-Shop", req.URL.Host)
	if req.URL.Host != r.to {
		c.URL.Scheme, c.URL.Host, c.Host = "http", r.to, r.to
	}
	return http.DefaultTransport.RoundTrip(c)
}

// fakeWeb stands in for the search site and two other shops. The marketplaces
// refuse, unless a test gives their pages in shops (keyed by host).
func fakeWeb(t *testing.T, shops ...map[string]http.HandlerFunc) *httptest.Server {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if host := r.Header.Get("X-Shop"); host != "" && host != r.Host {
			for _, m := range shops {
				if h := m[host]; h != nil {
					h(w, r)
					return
				}
			}
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		q := r.FormValue("q")
		// The search for a marketplace's own pages starts with "site:".
		q = regexp.MustCompile(`^site:\S+ `).ReplaceAllString(q, "")
		switch {
		case r.URL.Path == "/page":
			fmt.Fprint(w, `<script type="application/ld+json">{"@graph":[{"@type":"Product","name":"Sony WH-1000XM4",
			"offers":{"price":"15,500","priceCurrency":"INR","itemCondition":"https://schema.org/RefurbishedCondition"}}]}</script>`)
		case strings.HasSuffix(q, " used"):
			fmt.Fprint(w, ddgPage(
				hit{"Sony WH-1000XM4 in Pune", "https://www.olx.in/item/audio-sony-iid-1", "Good condition, Rs 11,000"},
				hit{"Sony WH-1000XM4", "https://www.olx.in/item/audio-sony-iid-2", "Asking ₹12,500 negotiable"},
				hit{"Sony WH1000XM4 headset", "https://www.olx.in/item/audio-sony-iid-3", "₹12,000"},
				hit{"Sony WH-1000XM3", "https://www.olx.in/item/audio-sony-iid-4", "₹7,000"}))
		case strings.HasSuffix(q, " refurbished"):
			fmt.Fprint(w, ddgPage(
				hit{"Sony WH-1000XM4 - Refurbished", "https://www.cashify.in/buy-refurbished-audio-devices/renewed-sony-wh-1000xm4", "Buy at ₹15,500 with warranty"},
				hit{"Sell old Sony WH-1000XM4", "https://www.cashify.in/sell-old-audio/sony-wh-1000xm4", "Get up to ₹6,000"}))
		default:
			fmt.Fprint(w, ddgPage(
				hit{"Sony WH-1000XM4 Wireless", "https://www.amazon.in/dp/B000000001", "₹23,490 M.R.P: ₹29,990"},
				hit{"Sony WH-1000XM4 headphones", "https://www.amazon.in/Sony/dp/B000000002", "Buy at ₹19,990. EMI from ₹970/month"},
				hit{"Sony WH-1000XM4 Black", "https://www.amazon.in/dp/B000000003", "Deal price Rs. 22,990 (MRP ₹29,990)"},
				hit{"Case for Sony WH-1000XM4", "https://www.amazon.in/dp/B000000004", "₹799"},
				hit{"Sony WH-1000XM4 price", "https://e.example/sony", "Sony WH-1000XM4 is ₹9,999 here"}))
		}
	}))
	oldDDG, oldBing, oldPause, oldPage, oldAI := ddgURL, bingURL, searchPause, pageClient, aiAddresses
	host := strings.TrimPrefix(srv.URL, "http://")
	ddgURL, bingURL, searchPause, pageClient, aiAddresses = srv.URL+"/search", srv.URL+"/bing", 0, &http.Client{Transport: reroute{host}}, nil
	robotsCache = map[string]robotsFile{}
	t.Cleanup(func() {
		ddgURL, bingURL, searchPause, pageClient, aiAddresses = oldDDG, oldBing, oldPause, oldPage, oldAI
		srv.Close()
	})
	return srv
}

// When a marketplace refuses, its listings come from search results instead.
func TestFallback(t *testing.T) {
	var asked []string
	refuse := func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.Header.Get("X-Shop")+r.URL.Path)
		w.WriteHeader(http.StatusServiceUnavailable)
	}
	fakeWeb(t, map[string]http.HandlerFunc{"www.amazon.in": refuse, "www.olx.in": refuse, "www.cashify.in": refuse})
	rep := runAgent(context.Background(), "Sony WH-1000XM4", regions["IN"])
	want := []float64{22990, 12000, 15500}
	for i, c := range rep.Columns {
		if c.Typical != want[i] || !strings.Contains(c.Note, "refused the request") || !strings.Contains(c.Note, "web search results about "+c.Source) {
			t.Errorf("%s: got %v %q (%+v), want %v", c.Name, c.Typical, c.Note, c.Offers, want[i])
		}
	}
	// A shop that says no is not asked again, not even for listing pages.
	if !slices.Equal(asked, []string{"www.amazon.in/robots.txt", "www.olx.in/robots.txt", "www.cashify.in/robots.txt"}) {
		t.Error(asked)
	}
	t.Log(strings.Join(rep.Steps, "\n"))
}

func amazonCard(asin, title, price, mrp string) string {
	link := "/Some-Name/dp/" + asin + "/ref=sr_1_1?keywords=x"
	return `<div data-asin="` + asin + `" data-component-type="s-search-result"><a href="` + link + `"><img class="s-image" alt="` + title + `"></a>
	<a href="/dp/B0OTHERCOL/ref=swatch">+2 colours</a><a href="` + link + `"><h2 aria-label="` + title + `"><span>` + title + `</span></h2></a>
	<a href="` + link + `"><span class="a-price"><span class="a-offscreen">₹` + price + `</span><span aria-hidden="true"><span class="a-price-symbol">₹</span><span class="a-price-whole">` + price + `</span></span></span>
	<span>M.R.P: </span><span class="a-price a-text-price"><span class="a-offscreen">₹` + mrp + `</span><span aria-hidden="true">₹` + mrp + `</span></span></a></div>`
}

func olxCard(id, title, price string) string {
	return `<li data-aut-id="itemBox"><a href="/item/audio-mp3-c1-iid-` + id + `"><figure><img src="x.jpg" alt="` + title + `"></figure>
	<div><span data-aut-id="itemPrice">₹ ` + price + `</span><span>DEC 20</span><span data-aut-id="itemTitle">` + title + `</span><span>Kothrud, Pune</span></div></a></li>`
}

func ebayCard(id, title, price string) string {
	return `<li class="s-card"><a href="https://www.ebay.com/itm/` + id + `?hash=abc"><div role="heading" aria-level="3" class="s-card__title"><span>` + title + `</span></div></a>
	<div><span class="s-card__price">$` + price + `</span></div><div>+$12.50 delivery</div></li>`
}

func shopPage(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, "<html><head><script>var x = '₹1';</script></head><body>"+body+"</body></html>")
	}
}

func TestDirectIndia(t *testing.T) {
	var asked []string
	note := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/robots.txt" {
				asked = append(asked, r.Header.Get("X-Shop")+r.URL.RequestURI())
			}
			h(w, r)
		}
	}
	srv := fakeWeb(t, map[string]http.HandlerFunc{
		"www.amazon.in": note(shopPage(amazonCard("B000000001", "Sony WH-1000XM4 Wireless Headphones, Black", "22,990", "29,990") +
			amazonCard("B000000002", "Hard Case for Sony WH-1000XM4", "799", "999") +
			amazonCard("B000000003", "Sony WH-1000XM4 Silver", "23,990", "29,990") +
			amazonCard("B000000004", "(Renewed) Sony WH-1000XM4", "15,000", "29,990") +
			amazonCard("B000000005", "Sony WH-1000XM5 Headphones", "29,990", "34,990") +
			amazonCard("B000000006", "Sony WH-1000XM4 Blue", "21,990", "29,990"))),
		"www.olx.in": note(shopPage(olxCard("11", "Sony WH-1000XM4 headphones", "12,000") + olxCard("12", "Sony wh1000xm4", "11,500") +
			olxCard("13", "Boat headphones", "900") + olxCard("14", "Sony WH-1000XM4 with box", "13,000"))),
		"www.cashify.in": note(shopPage(`<h1>Sony WH-1000XM4 - Refurbished</h1><div>₹15,499</div><div><s>₹29,990</s></div><div>48% off</div>
			<div>₹1,292/month EMI</div><h3>Sony WH-1000XM5 - Refurbished</h3><div>₹21,999</div>`)),
	})
	searched := false
	ddgURL, bingURL = srv.URL+"/nothing", srv.URL+"/nothing"
	rep := runAgent(context.Background(), "Sony WH-1000XM4", regions["IN"])
	for _, step := range rep.Steps {
		searched = searched || strings.Contains(step, "search")
	}
	want := []struct {
		source, first string
		typical       float64
		n             int
	}{
		{"Amazon", "https://www.amazon.in/dp/B000000001", 22990, 3},
		{"OLX", "https://www.olx.in/item/audio-mp3-c1-iid-11", 12000, 3},
		{"Cashify", "https://www.cashify.in/buy-refurbished-audio-devices/renewed-sony-wh-1000xm4", 15499, 1},
	}
	for i, c := range rep.Columns {
		w := want[i]
		if c.Source != w.source || c.Typical != w.typical || len(c.Offers) != w.n || c.Offers[0].URL != w.first {
			t.Errorf("%s: %+v", c.Name, c)
		}
	}
	if searched || len(rep.Warnings) != 0 {
		t.Error("searched or warned", rep.Steps, rep.Warnings)
	}
	if !slices.Equal(asked, []string{"www.amazon.in/s?k=Sony+WH-1000XM4", "www.olx.in/items/q-sony-wh-1000xm4",
		"www.cashify.in/buy-refurbished-audio-devices/renewed-sony-wh-1000xm4"}) {
		t.Error(asked)
	}
}

func TestDirectAbroad(t *testing.T) {
	var conditions []string
	fakeWeb(t, map[string]http.HandlerFunc{
		"www.amazon.com": shopPage(""),
		"www.ebay.com": func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/robots.txt" {
				conditions = append(conditions, r.FormValue("LH_ItemCondition"))
			}
			price := "210.00"
			if r.FormValue("LH_ItemCondition") != "3000" {
				price = "250.00"
			}
			shopPage(ebayCard("123456", "Shop on eBay", "20.00")+ebayCard("256012345678", "Sony WH-1000XM4 Headphones", price))(w, r)
		},
	})
	rep := runAgent(context.Background(), "Sony WH-1000XM4", regions["US"])
	u, r := rep.Columns[1], rep.Columns[2]
	if u.Source != "eBay" || u.Typical != 210 || r.Source != "eBay" || r.Typical != 250 || u.Offers[0].URL != "https://www.ebay.com/itm/256012345678" {
		t.Errorf("%+v %+v", u, r)
	}
	if !slices.Equal(conditions, []string{"3000", "2000|2010|2020|2030|2500"}) {
		t.Error(conditions)
	}
}

// A shop page that loads but lacks the item still lets listing pages be opened.
func TestFallbackOpensPages(t *testing.T) {
	var srv *httptest.Server
	srv = fakeWeb(t, map[string]http.HandlerFunc{
		"www.cashify.in": func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/77") {
				fmt.Fprint(w, `<script type="application/ld+json">{"@type":"Product","name":"Sony WH-1000XM4",
				"offers":{"price":"15,750","priceCurrency":"INR"}}</script>`)
				return
			}
			http.NotFound(w, r)
		},
	})
	search := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, ddgPage(hit{"Sony WH-1000XM4 - Refurbished", "https://www.cashify.in/buy-refurbished-audio-devices/renewed-sony-wh-1000xm4/77", "Warranty included"}))
	}))
	defer search.Close()
	ddgURL = search.URL
	_ = srv
	rep := runAgent(context.Background(), "Sony WH-1000XM4", regions["IN"])
	if c := rep.Columns[2]; c.Typical != 15750 {
		t.Errorf("%+v %v", c, rep.Steps)
	}
}

func TestRobots(t *testing.T) {
	const file = `# comment
User-agent: Googlebot
Disallow: /

User-agent: *
Disallow: /private/
Allow: /private/ok
Disallow: /*?sort=
Disallow: /exact$
`
	for path, want := range map[string]bool{"/": true, "/s?k=phone": true, "/private/x": false, "/private/ok": true,
		"/list?sort=price": false, "/exact": false, "/exactly": true} {
		if robotsAllows(file, path) != want {
			t.Error(path, "want", want)
		}
	}
	if robotsAllows("User-agent: MyPocket\nDisallow: /\n\nUser-agent: *\nDisallow:\n", "/a") {
		t.Error("rules naming this app ignored")
	}
	// A disallowed page is never requested.
	var asked []string
	fakeWeb(t, map[string]http.HandlerFunc{"www.olx.in": func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.Path)
		fmt.Fprint(w, "User-agent: *\nDisallow: /items/\n")
	}})
	rep := runAgent(context.Background(), "Sony WH-1000XM4", regions["IN"])
	if !slices.Equal(asked, []string{"/robots.txt"}) || !strings.Contains(rep.Columns[1].Note, "rules do not allow") {
		t.Error(asked, rep.Columns[1].Note)
	}
}

// A human check is a refusal, and so is being redirected somewhere disallowed.
func TestShopSaysNo(t *testing.T) {
	var asked []string
	fakeWeb(t, map[string]http.HandlerFunc{
		"www.amazon.in": shopPage(`<h4>Enter the characters you see below</h4>`),
		"www.olx.in": func(w http.ResponseWriter, r *http.Request) {
			asked = append(asked, r.URL.Path)
			switch r.URL.Path {
			case "/robots.txt":
				fmt.Fprint(w, "User-agent: *\nDisallow: /login\n")
			default:
				http.Redirect(w, r, "https://www.olx.in/login", http.StatusFound)
			}
		},
		"www.cashify.in": func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusInternalServerError) },
	})
	rep := runAgent(context.Background(), "Sony WH-1000XM4", regions["IN"])
	if !strings.Contains(rep.Columns[0].Note, "refused the request") || !strings.Contains(rep.Columns[1].Note, "rules do not allow") {
		t.Error(rep.Columns[0].Note, rep.Columns[1].Note)
	}
	if slices.Contains(asked, "/login") {
		t.Error("followed a redirect to a disallowed page", asked)
	}
	if isBlockPage("<p>This site is protected by reCAPTCHA</p>") || isBlockPage("<p>Access denied</p>"+strings.Repeat("<p>product</p>", 500)) {
		t.Error("ordinary page taken for a block")
	}
}

func TestSources(t *testing.T) {
	for code, want := range map[string]string{"IN": "Amazon amazon.in, OLX olx.in, Cashify cashify.in",
		"US": "Amazon amazon.com, eBay ebay.com, eBay ebay.com", "GB": "Amazon amazon.co.uk, eBay ebay.co.uk, eBay ebay.co.uk"} {
		var got []string
		for c := condNew; c <= condRefurb; c++ {
			s := siteFor(c, regions[code])
			got = append(got, s.name+" "+s.domain)
		}
		if strings.Join(got, ", ") != want {
			t.Error(code, got)
		}
	}
	const buy = "https://www.cashify.in/buy-refurbished-"
	for item, want := range map[string][]string{
		"iPhone 13 128GB":    {"mobile-phones/renewed-apple-iphone-13", "mobile-phones/apple"},
		"Samsung Galaxy S23": {"mobile-phones/renewed-samsung-galaxy-s23", "mobile-phones/samsung"},
		"Galaxy Watch 4":     {"smart-watches/renewed-samsung-galaxy-watch-4", "smart-watches"},
		"MacBook Air M1":     {"laptops/renewed-apple-macbook-air-m1", "laptops/apple"},
		"Sony WH-1000XM4":    {"audio-devices/renewed-sony-wh-1000xm4", "audio-devices"},
		"cricket bat":        {"gadgets/all-gadgets"},
	} {
		for i := range want {
			want[i] = buy + want[i]
		}
		if got := cashifyPages(item); !slices.Equal(got, want) {
			t.Error(item, got)
		}
	}
}

func TestCardTraps(t *testing.T) {
	amazon := siteFor(condNew, regions["US"])
	got := parseCards(`<div data-asin="B000000001"><h2><span>Sony</span></h2><a href="/dp/B000000001"><h2><span>WH-1000XM4</span></h2></a>
		<span>No featured offers available</span><span>$180.00</span><span>(12 used &amp; new offers)</span></div>
		<div data-asin="B000000002"><h2><span>Sony</span></h2><a href="/dp/B000000002"><h2><span>WH-1000XM4</span></h2></a><span>$248.00</span></div>`,
		"https://www.amazon.com/s?k=x", amazon, regions["US"])
	if len(got) != 1 || got[0].title != "Sony WH-1000XM4" || got[0].price != 248 {
		t.Errorf("amazon: %+v", got)
	}
	// The page's own headings after the last card are not its title.
	olx := siteFor(condUsed, regions["IN"])
	for _, card := range []string{
		olxCard("11", "Sony WH-1000XM4", "12,000"),
		`<a href="/item/x-iid-11"><h2>Sony WH-1000XM4</h2><span>₹ 12,000</span></a>`,
	} {
		got = parseCards(card+strings.Repeat("<div></div>", 100)+`<h2>Popular Locations</h2>`, "https://www.olx.in/items/q-x", olx, regions["IN"])
		if len(got) != 1 || got[0].title != "Sony WH-1000XM4" {
			t.Errorf("olx: %+v", got)
		}
	}
}

func TestSearchResultTitle(t *testing.T) {
	for _, c := range []struct {
		item, title, url, snippet string
		want                      int
	}{
		{"Sony PlayStation 4", "Sony WH-1000XM4 - Refurbished", "https://www.cashify.in/buy-refurbished-x/renewed-sony-playstation-4", "₹16,249", 0},
		{"iPhone 13", "Apple iPhone 14 - Refurbished", "https://www.cashify.in/buy-refurbished-x/renewed-apple-iphone-14", "Upgrade from iPhone 13. ₹35,000", 0},
		{"Sony WH-1000XM4", "WH-1000XM4 headphones - Refurbished", "https://www.cashify.in/buy-refurbished-x/renewed-sony-wh-1000xm4", "₹15,499", 1},
	} {
		col := &collector{q: parseQuery(c.item), reg: regions["IN"], cond: condRefurb, seen: map[string]bool{}}
		col.add(hit{c.title, c.url, c.snippet})
		if len(col.offers) != c.want {
			t.Errorf("%s / %s: %+v", c.item, c.title, col.offers)
		}
	}
}

// Cashify's list cards often have no links, only names and prices.
func TestCashifyList(t *testing.T) {
	list := `<div>₹13,500 OFF</div><div><img alt="x"><div>Apple iPhone 13 - Refurbished</div><span>₹28,999</span><span>₹59,900</span><span>₹27,831</span>(after offers)</div>
	<div><div>Apple iPhone 13 Pro - Refurbished</div><span>₹39,999</span></div>
	<div><div>Apple iPhone 12 - Refurbished</div><span>-70%</span><span>₹7,499</span><span>₹24,999</span></div>`
	var got []string
	for _, l := range parseCashify(list, "https://www.cashify.in/x", regions["IN"]) {
		got = append(got, fmt.Sprintf("%s=%v", l.title, l.price))
	}
	want := []string{"Apple iPhone 13 - Refurbished=28999", "Apple iPhone 13 Pro - Refurbished=39999", "Apple iPhone 12 - Refurbished=7499"}
	if !slices.Equal(got, want) {
		t.Error(got)
	}
}

func TestLocalAI(t *testing.T) {
	fakeWeb(t)
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			fmt.Fprint(w, `{"data":[{"id":"llama3:70b"},{"id":"qwen2.5:1b"}]}`)
			return
		}
		fmt.Fprint(w, `{"choices":[{"message":{"content":"Here: [1, 2, 4, 5, 6, 7, 99]"}}]}`)
	}))
	defer model.Close()
	aiAddresses = []string{model.URL}
	rep := runAgent(context.Background(), "Sony WH-1000XM4", regions["IN"])
	if !strings.Contains(strings.Join(rep.Steps, "\n"), "Local AI (qwen2.5:1b) removed 1 of 7") {
		t.Fatal(rep.Steps)
	}
	for name, small := range map[string]bool{"gemma3:270m": true, "qwen3:0.6b": true, "llama3.2:1b": true, "qwen2.5:1.5b-instruct-q4_K_M": true,
		"llama3:70b": false, "llama3.1:8b": false, "qwen2.5:14b": false, "model:11b": false, "gemma:31b": false} {
		if smallModelRe.MatchString(name) != small {
			t.Error("model size:", name)
		}
	}
}

func TestBlocked(t *testing.T) {
	fakeWeb(t)
	refused := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(202) }))
	defer refused.Close()
	ddgURL, bingURL = refused.URL, refused.URL
	rep := runAgent(context.Background(), "Sony WH-1000XM4", regions["IN"])
	if len(rep.Warnings) != 1 || rep.Columns[0].Typical != 0 || len(rep.Columns[0].Links) == 0 {
		t.Fatalf("%+v", rep)
	}
}

func TestRequestChecks(t *testing.T) {
	send := func(origin, body string) int {
		r := httptest.NewRequest("POST", "/api/price", strings.NewReader(body))
		r.Header.Set("Origin", origin)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		handlePrice(w, r, "http://127.0.0.1:47615")
		return w.Code
	}
	if c := send("https://evil.example", `{"item":"phone","region":"IN"}`); c != 403 {
		t.Error("other website:", c)
	}
	for _, b := range []string{`{"item":"x","region":"IN"}`, `{"item":"phone","region":"ZZ"}`, `{"item":"!!!","region":"IN"}`} {
		if c := send("http://127.0.0.1:47615", b); c != 400 {
			t.Error(b, c)
		}
	}
}

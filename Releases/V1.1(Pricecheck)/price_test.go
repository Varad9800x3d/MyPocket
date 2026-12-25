package main

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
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
	c := &collector{q: parseQuery("iPhone 13"), reg: regions["IN"], cond: condRefurb, seen: map[string]bool{}, hosts: map[string]int{}}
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
	if len(kept) != 4 || typical != 13250 || low != 12000 || high != 14000 || conf != "good" {
		t.Fatal(kept, typical, low, high, conf)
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

// fakeWeb stands in for the search site and two shops.
func fakeWeb(t *testing.T) *httptest.Server {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.FormValue("q")
		switch {
		case r.URL.Path == "/page":
			fmt.Fprint(w, `<script type="application/ld+json">{"@graph":[{"@type":"Product","name":"Sony WH-1000XM4",
			"offers":{"price":"15,500","priceCurrency":"INR","itemCondition":"https://schema.org/RefurbishedCondition"}}]}</script>`)
		case strings.Contains(q, "second hand"):
			fmt.Fprint(w, ddgPage(
				hit{"Sony WH-1000XM4 second hand", "https://a.example/u1", "Good condition, Rs 11,000"},
				hit{"Used Sony WH-1000XM4", "https://b.example/u2", "Asking ₹12,500 negotiable"},
				hit{"Sony WH1000XM4 pre-owned", "https://c.example/u3", "₹12,000"},
				hit{"Used Sony WH-1000XM3", "https://d.example/u4", "₹7,000"}))
		case strings.Contains(q, "refurbished"):
			fmt.Fprint(w, ddgPage(hit{"Refurbished Sony WH-1000XM4", srv.URL + "/page", "Tested, with warranty"}))
		case strings.Contains(q, "renewed"):
			fmt.Fprint(w, ddgPage())
		default:
			fmt.Fprint(w, ddgPage(
				hit{"Sony WH-1000XM4 price in India", "https://e.example/sony", "Sony WH-1000XM4 price in India is ₹23,490."},
				hit{"Sony WH-1000XM4 headphones", "https://f.example/p", "Buy at ₹19,990. EMI from ₹970/month"},
				hit{"Buy Sony WH-1000XM4 online", "https://g.example/p", "Deal price Rs. 22,990 (MRP ₹29,990)"},
				hit{"Case for Sony WH-1000XM4", "https://h.example/case", "₹799"},
				hit{"Sony WH-1000XM4 launched", "https://i.example/news", "Priced at Rs 29,990"}))
		}
	}))
	oldDDG, oldBing, oldPause, oldPage, oldAI := ddgURL, bingURL, searchPause, pageClient, aiAddresses
	ddgURL, bingURL, searchPause, pageClient, aiAddresses = srv.URL+"/search", srv.URL+"/bing", 0, http.DefaultClient, nil
	t.Cleanup(func() {
		ddgURL, bingURL, searchPause, pageClient, aiAddresses = oldDDG, oldBing, oldPause, oldPage, oldAI
		srv.Close()
	})
	return srv
}

func TestAgent(t *testing.T) {
	fakeWeb(t)
	rep := runAgent(context.Background(), "Sony WH-1000XM4", regions["IN"])
	want := []float64{22990, 12000, 15500}
	for i, c := range rep.Columns {
		if c.Typical != want[i] {
			t.Errorf("%s: got %v (%+v), want %v", c.Name, c.Typical, c.Offers, want[i])
		}
	}
	t.Log(strings.Join(rep.Steps, "\n"))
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

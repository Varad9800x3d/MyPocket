// Getting information from the internet: shop pages, and two search sites (no
// account or key needed) for when a shop cannot be read directly.
package main

import (
	"context"
	"encoding/base64"
	"errors"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// The program says honestly what it is. Sites that refuse it are skipped.
const userAgent = "Mozilla/5.0 (compatible; MyPocket/1.1; +https://github.com/Varad9800x3d/Pocket-Tracker)"

var (
	ddgURL       = "https://html.duckduckgo.com/html/"
	bingURL      = "https://www.bing.com/search"
	searchPause  = 900 * time.Millisecond
	searchClient = &http.Client{Timeout: 12 * time.Second}
	pageClient   = &http.Client{
		Timeout: 12 * time.Second,
		Transport: &http.Transport{
			// Links come from search results, so never let one reach this
			// computer or the home network.
			DialContext:       (&net.Dialer{Timeout: 5 * time.Second, Control: publicOnly}).DialContext,
			ForceAttemptHTTP2: true,
		},
	}
	errBlocked = errors.New("refused the automated request")
)

func publicOnly(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return errors.New("not a public address")
	}
	return nil
}

func fetch(c *http.Client, req *http.Request, reg region, limit int64) (int, string, error) {
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml")
	req.Header.Set("Accept-Language", reg.lang+",en;q=0.7")
	res, err := c.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, limit))
	return res.StatusCode, string(b), err
}

type hit struct{ title, url, snippet string }

var (
	tagRe  = regexp.MustCompile(`<[^>]*>`)
	hrefRe = regexp.MustCompile(`\bhref="([^"]*)"`)

	ddgLinkRe  = regexp.MustCompile(`(?s)(<a\b[^>]*class="[^"]*\bresult__a\b[^"]*"[^>]*>)(.*?)</a>`)
	ddgSnipRe  = regexp.MustCompile(`(?s)class="[^"]*\bresult__snippet\b[^"]*"[^>]*>(.*?)</(?:a|div)>`)
	bingLinkRe = regexp.MustCompile(`(?s)<h2[^>]*>\s*(<a\b[^>]*>)(.*?)</a>`)
	bingSnipRe = regexp.MustCompile(`(?s)<p\b[^>]*>(.*?)</p>`)
)

func plain(s string) string {
	s = html.UnescapeString(tagRe.ReplaceAllString(s, ""))
	return strings.Join(strings.Fields(s), " ")
}

// realURL unwraps the redirect links that search sites use.
func realURL(href string) string {
	href = html.UnescapeString(href)
	if strings.HasPrefix(href, "//") {
		href = "https:" + href
	}
	u, err := url.Parse(href)
	if err != nil {
		return ""
	}
	switch {
	case strings.HasSuffix(u.Hostname(), "duckduckgo.com"):
		if u.Path == "/y.js" { // advert
			return ""
		}
		return webURL(u.Query().Get("uddg"))
	case strings.HasSuffix(u.Hostname(), "bing.com") && u.Path == "/ck/a":
		p := u.Query().Get("u")
		if len(p) < 3 {
			return ""
		}
		b, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(p[2:], "="))
		if err != nil {
			return ""
		}
		return webURL(string(b))
	}
	return webURL(href)
}

func webURL(s string) string {
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return ""
	}
	return u.String()
}

func parseResults(page string, linkRe, snipRe *regexp.Regexp) []hit {
	var out []hit
	links := linkRe.FindAllStringSubmatchIndex(page, -1)
	for i, m := range links {
		end := len(page)
		if i+1 < len(links) {
			end = links[i+1][0]
		}
		href := hrefRe.FindStringSubmatch(page[m[2]:m[3]])
		if href == nil {
			continue
		}
		h := hit{title: plain(page[m[4]:m[5]]), url: realURL(href[1])}
		if s := snipRe.FindStringSubmatch(page[m[1]:end]); s != nil {
			h.snippet = plain(s[1])
		}
		if h.url != "" {
			out = append(out, h)
		}
	}
	return out
}

func searchDDG(ctx context.Context, q string, reg region) ([]hit, error) {
	form := url.Values{"q": {q}, "kl": {reg.ddg}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ddgURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	code, body, err := fetch(searchClient, req, reg, 1_500_000)
	if err != nil {
		return nil, err
	}
	if code != http.StatusOK || strings.Contains(body, "anomaly-modal") || strings.Contains(body, "challenge-form") {
		return nil, errBlocked
	}
	return parseResults(body, ddgLinkRe, ddgSnipRe), nil
}

func searchBing(ctx context.Context, q string, reg region) ([]hit, error) {
	v := url.Values{"q": {q}, "cc": {reg.code}, "setlang": {reg.lang}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, bingURL+"?"+v.Encode(), nil)
	if err != nil {
		return nil, err
	}
	code, body, err := fetch(searchClient, req, reg, 1_500_000)
	if err != nil {
		return nil, err
	}
	hits := parseResults(body, bingLinkRe, bingSnipRe)
	if code != http.StatusOK || (len(hits) == 0 && strings.Contains(strings.ToLower(body), "captcha")) {
		return nil, errBlocked
	}
	return hits, nil
}

// searcher tries each search site in turn and stops asking one that refuses.
type searcher struct {
	reg     region
	refused map[string]bool
	asked   bool
}

func (s *searcher) search(ctx context.Context, q string) (hits []hit, site string, err error) {
	engines := []struct {
		name string
		run  func(context.Context, string, region) ([]hit, error)
	}{{"DuckDuckGo", searchDDG}, {"Bing", searchBing}}
	err = errBlocked
	for _, e := range engines {
		if s.refused[e.name] {
			continue
		}
		if s.asked { // go gently, so the sites do not block us
			select {
			case <-ctx.Done():
				return nil, "", ctx.Err()
			case <-time.After(searchPause):
			}
		}
		s.asked = true
		hits, err = e.run(ctx, q, s.reg)
		if errors.Is(err, errBlocked) {
			s.refused[e.name] = true
		}
		if err == nil && len(hits) > 0 {
			return hits, e.name, nil
		}
	}
	return nil, "", err
}

// ---------- listing pages ----------

var (
	ldRe   = regexp.MustCompile(`(?is)<script[^>]*type=["']application/ld\+json["'][^>]*>(.*?)</script>`)
	metaRe = regexp.MustCompile(`(?is)<meta\b[^>]*>`)
	attrRe = regexp.MustCompile(`(?is)\b(name|property|content)\s*=\s*(?:"([^"]*)"|'([^']*)')`)
)

type pageOffer struct {
	name, currency, condition, url string
	price                          float64
}

func ldNumber(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case string:
		f, _ := strconv.ParseFloat(strings.ReplaceAll(strings.TrimSpace(n), ",", ""), 64)
		return f
	}
	return 0
}

// walkLD collects product offers from the structured data many shops publish.
func walkLD(v any, depth int, out *[]pageOffer) {
	if depth > 8 {
		return
	}
	switch t := v.(type) {
	case []any:
		for _, x := range t {
			walkLD(x, depth+1, out)
		}
	case map[string]any:
		name, _ := t["name"].(string)
		offers := t["offers"]
		if name != "" && offers != nil {
			list, ok := offers.([]any)
			if !ok {
				list = []any{offers}
			}
			for _, o := range list {
				m, ok := o.(map[string]any)
				if !ok {
					continue
				}
				price := ldNumber(m["price"])
				if price == 0 {
					price = ldNumber(m["lowPrice"])
				}
				cur, _ := m["priceCurrency"].(string)
				cond, _ := m["itemCondition"].(string)
				if cond == "" {
					cond, _ = t["itemCondition"].(string)
				}
				link, _ := m["url"].(string)
				if link == "" {
					link, _ = t["url"].(string)
				}
				*out = append(*out, pageOffer{name, cur, cond, link, price})
			}
		}
		for _, x := range t {
			walkLD(x, depth+1, out)
		}
	}
}

// pagePrice reads one listing page and returns its price for this item.
func pagePrice(ctx context.Context, h hit, q query, reg region, c condition) (float64, bool) {
	body, err := getPage(ctx, h.url, reg)
	if err != nil {
		return 0, false
	}
	wanted := func(name string) bool {
		return relevant(q, name) && !wrongItem(q, name) && !accessory(q, name)
	}
	if u, err := url.Parse(h.url); err == nil && strings.HasSuffix(u.Hostname(), "cashify.in") {
		for _, l := range parseCashify(body, h.url, reg) {
			if wanted(l.title) {
				return l.price, true
			}
		}
	}

	found := structuredData(body)
	var prices []float64
	for _, o := range found {
		if o.price <= 0 || !strings.EqualFold(o.currency, reg.currency) || !wanted(o.name) {
			continue
		}
		switch {
		case strings.Contains(o.condition, "Damaged"),
			strings.Contains(o.condition, "Refurbished") && c != condRefurb,
			strings.Contains(o.condition, "UsedCondition") && c != condUsed,
			strings.Contains(o.condition, "NewCondition") && c != condNew:
			continue
		}
		prices = append(prices, o.price)
	}
	if len(prices) > 0 {
		return median(prices), true
	}
	if len(found) > 0 { // the page lists products, just not ours
		return 0, false
	}

	// Fall back to the page's short description.
	for _, tag := range metaRe.FindAllString(body, -1) {
		a := map[string]string{}
		for _, m := range attrRe.FindAllStringSubmatch(tag, -1) {
			a[strings.ToLower(m[1])] = html.UnescapeString(m[2] + m[3])
		}
		key := strings.ToLower(a["name"] + a["property"])
		if key == "description" || key == "og:description" {
			for _, p := range findPrices(a["content"], reg) {
				if !wrongItem(q, p.label) {
					return p.value, true
				}
			}
		}
	}
	return 0, false
}

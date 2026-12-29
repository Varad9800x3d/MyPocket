// Each site says in /robots.txt which pages programs may read. The agent
// obeys it (RFC 9309).
package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

var (
	errRobots   = errors.New("the site's robots rules do not allow programs to read this page")
	errNotFound = errors.New("page not found")

	robotsMu    sync.Mutex
	robotsCache = map[string]robotsFile{}
)

type robotsFile struct {
	text string
	read time.Time
}

func robotsMatch(pattern, path string) bool {
	anchored := strings.HasSuffix(pattern, "$")
	parts := strings.Split(strings.TrimSuffix(pattern, "$"), "*")
	for i := range parts {
		parts[i] = regexp.QuoteMeta(parts[i])
	}
	expr := "^" + strings.Join(parts, ".*")
	if anchored {
		expr += "$"
	}
	ok, err := regexp.MatchString(expr, path)
	return err == nil && ok
}

// robotsAllows applies the rules for "mypocket" if there are any, else "*".
// The longest matching rule wins, and Allow wins a tie.
func robotsAllows(robots, path string) bool {
	type rule struct {
		allow   bool
		pattern string
	}
	var ours, everyone []rule
	var agents []string
	named, inRules := false, false
	for _, line := range strings.Split(robots, "\n") {
		line, _, _ = strings.Cut(line, "#")
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key, value = strings.ToLower(strings.TrimSpace(key)), strings.TrimSpace(value)
		switch key {
		case "user-agent":
			if inRules {
				agents, inRules = nil, false
			}
			agents = append(agents, strings.ToLower(value))
			named = named || strings.EqualFold(value, "mypocket")
		case "allow", "disallow":
			inRules = true
			if value == "" {
				continue
			}
			for _, a := range agents {
				switch a {
				case "mypocket":
					ours = append(ours, rule{key == "allow", value})
				case "*":
					everyone = append(everyone, rule{key == "allow", value})
				}
			}
		}
	}
	rules := everyone
	if named {
		rules = ours
	}
	allowed, best := true, -1
	for _, r := range rules {
		if n := len(r.pattern); (n > best || (n == best && r.allow)) && robotsMatch(r.pattern, path) {
			allowed, best = r.allow, n
		}
	}
	return allowed
}

func checkRobots(ctx context.Context, u *url.URL, reg region) error {
	origin := u.Scheme + "://" + u.Host
	robotsMu.Lock()
	defer robotsMu.Unlock()
	f, ok := robotsCache[origin]
	if !ok || time.Since(f.read) > 24*time.Hour {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, origin+"/robots.txt", nil)
		if err != nil {
			return err
		}
		code, body, err := fetch(pageClient, req, reg, 500_000)
		switch {
		case err != nil:
			return err
		case code >= 500: // cannot tell what is allowed, so read nothing
			return errBlocked
		case code != http.StatusOK: // no rules published
			body = ""
		}
		f = robotsFile{body, time.Now()}
		robotsCache[origin] = f
	}
	path := u.EscapedPath()
	if u.RawQuery != "" {
		path += "?" + u.RawQuery
	}
	if !robotsAllows(f.text, path) {
		return errRobots
	}
	return nil
}

// getPage loads a shop page, if its rules allow, including the rules for any
// address it is redirected to. A refusal is final: the agent does not disguise
// itself or try another way in.
func getPage(ctx context.Context, link string, reg region) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
	if err != nil {
		return "", err
	}
	if err := checkRobots(ctx, req.URL, reg); err != nil {
		return "", err
	}
	client := *pageClient
	client.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("too many redirects")
		}
		return checkRobots(next.Context(), next.URL, reg)
	}
	code, body, err := fetch(&client, req, reg, 4_000_000)
	switch {
	case err != nil:
		return "", err
	case code == http.StatusNotFound || code == http.StatusGone:
		return "", errNotFound
	case code >= 500 && code != http.StatusServiceUnavailable: // a fault, not a refusal
		return "", fmt.Errorf("HTTP %d", code)
	case code != http.StatusOK:
		return "", errBlocked
	}
	return body, nil
}

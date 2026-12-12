// Package clearurls cleans tracking data from links using the ClearURLs catalog.
package clearurls

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	catalogURL      = "https://rules2.clearurls.xyz/data.minify.json"
	catalogRefresh  = 24 * time.Hour
	catalogRetry    = 5 * time.Minute
	maxCatalogBytes = 2 << 20
)

var catalogHTTPClient = &http.Client{Timeout: 5 * time.Second}

type catalogCache struct {
	mu          sync.Mutex
	providers   []provider
	nextRefresh time.Time
	refreshing  chan struct{}
	now         func() time.Time
	fetch       func(context.Context) ([]provider, error)
}

func (cache *catalogCache) get(ctx context.Context) []provider {
	cache.mu.Lock()
	if cache.currentTime().Before(cache.nextRefresh) {
		providers := cache.providers
		cache.mu.Unlock()
		return providers
	}
	if cache.refreshing != nil {
		done, providers := cache.refreshing, cache.providers
		cache.mu.Unlock()
		// With a previous catalog there is no reason to wait: serve it while
		// the single refresh runs. Without one, wait for that refresh.
		if providers != nil {
			return providers
		}
		select {
		case <-done:
		case <-ctx.Done():
			return nil
		}
		cache.mu.Lock()
		providers = cache.providers
		cache.mu.Unlock()
		return providers
	}

	done := make(chan struct{})
	cache.refreshing = done
	cache.mu.Unlock()

	fetch := fetchCatalog
	if cache.fetch != nil {
		fetch = cache.fetch
	}
	providers, err := fetch(ctx)

	cache.mu.Lock()
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("could not refresh ClearURLs rules", "error", err)
			cache.nextRefresh = cache.currentTime().Add(catalogRetry)
		}
	} else {
		cache.providers = providers
		cache.nextRefresh = cache.currentTime().Add(catalogRefresh)
	}
	cache.refreshing = nil
	close(done)
	providers = cache.providers
	cache.mu.Unlock()
	return providers
}

func (cache *catalogCache) currentTime() time.Time {
	if cache.now != nil {
		return cache.now()
	}
	return time.Now()
}

func fetchCatalog(ctx context.Context) ([]provider, error) {
	return fetchCatalogFrom(ctx, catalogHTTPClient, catalogURL)
}

func fetchCatalogFrom(ctx context.Context, client *http.Client, endpoint string) ([]provider, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, http.NoBody)
	if err != nil {
		return nil, err
	}

	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer func() { _ = response.Body.Close() }()

	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("ClearURLs catalog returned HTTP %d", response.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(response.Body, maxCatalogBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxCatalogBytes {
		return nil, fmt.Errorf("ClearURLs catalog exceeds %d bytes", maxCatalogBytes)
	}
	return readCatalog(bytes.NewReader(body))
}

type providerRules struct {
	URLPattern        string            `json:"urlPattern"`
	CompleteProvider  bool              `json:"completeProvider"`
	Rules             []string          `json:"rules"`
	RawRules          []string          `json:"rawRules"`
	ReferralMarketing []string          `json:"referralMarketing"`
	Exceptions        []string          `json:"exceptions"`
	Redirections      []string          `json:"redirections"`
	RedirectRules     []json.RawMessage `json:"redirectRules"`
}

type provider struct {
	pattern       *regexp.Regexp
	complete      bool
	parameters    []*regexp.Regexp
	rawRules      []*regexp.Regexp
	exceptions    []*regexp.Regexp
	redirections  []*regexp.Regexp
	redirectRules []compiledRedirect
}

func readCatalog(reader io.Reader) ([]provider, error) {
	var catalog struct {
		Providers json.RawMessage `json:"providers"`
	}

	if err := json.NewDecoder(reader).Decode(&catalog); err != nil {
		return nil, err
	}

	// Preserve catalog order when multiple providers match the same URL.
	decoder := json.NewDecoder(bytes.NewReader(catalog.Providers))
	token, err := decoder.Token()
	if err != nil {
		return nil, err
	}
	if token != json.Delim('{') {
		return nil, errors.New("ClearURLs providers must be an object")
	}

	var providers []provider
	for decoder.More() {
		name, err := decoder.Token()
		if err != nil {
			return nil, err
		}

		var rules providerRules
		if err := decoder.Decode(&rules); err != nil {
			return nil, err
		}

		pattern, err := regexp.Compile("(?i)" + rules.URLPattern)
		if err != nil || rules.URLPattern == "" {
			slog.Warn("skipping unsupported ClearURLs provider", "provider", name)
			continue
		}

		explicit := make([]redirectRule, 0, len(rules.RedirectRules))
		for _, rawRule := range rules.RedirectRules {
			var rule redirectRule
			decoder := json.NewDecoder(bytes.NewReader(rawRule))
			decoder.DisallowUnknownFields()
			if err := decoder.Decode(&rule); err == nil {
				explicit = append(explicit, rule)
			} else {
				slog.Debug("skipping ClearURLs redirect rule", "provider", name, "error", err)
			}
		}
		redirectRules, redirections := compileRedirects(explicit, rules.Redirections)
		providers = append(providers, provider{
			pattern:       pattern,
			complete:      rules.CompleteProvider,
			parameters:    compilePatterns(append(rules.Rules, rules.ReferralMarketing...), true),
			rawRules:      compilePatterns(rules.RawRules, false),
			exceptions:    compilePatterns(rules.Exceptions, false),
			redirections:  redirections,
			redirectRules: redirectRules,
		})
	}

	if _, err := decoder.Token(); err != nil {
		return nil, err
	}
	if len(providers) == 0 {
		return nil, errors.New("ClearURLs catalog has no usable providers")
	}
	return providers, nil
}

func compilePatterns(patterns []string, parameterNames bool) []*regexp.Regexp {
	compiled := make([]*regexp.Regexp, 0, len(patterns))
	for _, pattern := range patterns {
		if parameterNames {
			pattern = "^(?:" + pattern + ")$"
		}

		rule, err := regexp.Compile("(?i)" + pattern)
		if err != nil {
			slog.Warn("skipping unsupported ClearURLs expression", "error", err)
			continue
		}
		compiled = append(compiled, rule)
	}

	return compiled
}

func matches(rules []*regexp.Regexp, value string) bool {
	return slices.ContainsFunc(rules, func(rule *regexp.Regexp) bool {
		return rule.MatchString(value)
	})
}

func cleanURL(providers []provider, original string) string {
	if !validURL(original) {
		return original
	}

	current := original
	seen := map[string]bool{original: true}
	for range 10 {
		cleaned, redirected, blocked := cleanPass(providers, current)
		if blocked {
			return original
		}
		if !redirected {
			return cleaned
		}
		if seen[cleaned] {
			return original
		}
		seen[cleaned] = true
		current = cleaned
	}
	return original
}

func cleanPass(providers []provider, link string) (cleaned string, redirected, blocked bool) {
	// Providers run in catalog order and each sees the URL as changed by the
	// providers before it. The ClearURLs extension re-requests the URL after
	// the first change; this one-pass accumulation is the bot's equivalent,
	// so an exception is checked against the current form of the URL.
	current := link
	for _, rules := range providers {
		if !rules.pattern.MatchString(current) || matches(rules.exceptions, current) {
			continue
		}
		if rules.complete {
			// ClearURLs blocks these URLs outright. A bot cannot block a
			// message, so the caller leaves the link exactly as the author
			// wrote it, even after an earlier redirect or cleanup.
			return "", false, true
		}
		if target := explicitTarget(rules.redirectRules, current); target != "" {
			return target, true, false
		}
		if target := redirectTarget(rules.redirections, current); target != "" {
			return target, true, false
		}

		for _, rule := range rules.rawRules {
			current = rule.ReplaceAllString(current, "")
		}
		current = stripParameters(current, rules.parameters)
	}

	if !validURL(current) {
		return link, false, false
	}
	return current, false, false
}

func redirectTarget(rules []*regexp.Regexp, link string) string {
	for _, rule := range rules {
		captures := rule.FindStringSubmatch(link)
		if len(captures) < 2 {
			continue
		}

		target := captures[1]
		for strings.Contains(target, "%") {
			decoded, err := url.PathUnescape(target)
			if err != nil || !utf8.ValidString(decoded) || decoded == target {
				break
			}
			target = decoded
		}
		if validURL(target) {
			return target
		}
	}
	return ""
}

// validURL accepts only absolute HTTP(S) URLs without userinfo. Rejecting
// userinfo keeps a redirect target from disguising its host behind credentials.
func validURL(link string) bool {
	if strings.ContainsAny(link, "<>") || strings.ContainsFunc(link, func(char rune) bool {
		return unicode.IsSpace(char) || unicode.IsControl(char)
	}) {
		return false
	}
	parsed, err := url.Parse(link)
	return err == nil && parsed != nil && parsed.Hostname() != "" && parsed.User == nil &&
		(strings.EqualFold(parsed.Scheme, "http") || strings.EqualFold(parsed.Scheme, "https"))
}

func stripParameters(link string, rules []*regexp.Regexp) string {
	if len(rules) == 0 {
		return link
	}

	address, fragment, hasFragment := strings.Cut(link, "#")
	path, query, hasQuery := strings.Cut(address, "?")
	if hasQuery {
		address = path + filterFields("?", query, rules)
	}
	if hasFragment {
		route, fields, hasFields := strings.Cut(fragment, "?")
		if hasFields {
			return address + "#" + route + filterFields("?", fields, rules)
		}
		return address + filterFields("#", fragment, rules)
	}
	return address
}

func filterFields(prefix, fields string, rules []*regexp.Regexp) string {
	var filtered strings.Builder
	separator := "&"
	remaining := fields
	for {
		field, rest, more := strings.Cut(remaining, "&")
		key, _, hasValue := strings.Cut(field, "=")
		decoded, err := url.QueryUnescape(key)
		if !hasValue || (!matches(rules, key) && (err != nil || !matches(rules, decoded))) {
			if filtered.Len() == 0 {
				filtered.WriteString(prefix)
			} else {
				filtered.WriteString(separator)
			}
			filtered.WriteString(field)
		}

		if !more {
			break
		}

		remaining = rest
		separator = "&"
		if afterEntity, ok := strings.CutPrefix(remaining, "amp;"); ok {
			remaining = afterEntity
			separator = "&amp;"
		}
	}
	return filtered.String()
}

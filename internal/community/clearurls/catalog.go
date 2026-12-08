// internal/community/clearurls/catalog.go

// Package clearurls cleans tracking data from links using the ClearURLs catalog.
package clearurls

import (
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

const catalogURL = "https://rules2.clearurls.xyz/data.minify.json"

type catalogCache struct {
	mu          sync.Mutex
	providers   []provider
	nextRefresh time.Time
}

func (cache *catalogCache) get(ctx context.Context) []provider {
	cache.mu.Lock()
	defer cache.mu.Unlock()

	if time.Now().Before(cache.nextRefresh) {
		return cache.providers
	}

	providers, err := fetchCatalog(ctx)
	if err != nil {
		slog.Warn("could not refresh ClearURLs rules", "error", err)
		cache.nextRefresh = time.Now().Add(5 * time.Minute)
		return cache.providers
	}

	cache.providers = providers
	cache.nextRefresh = time.Now().Add(24 * time.Hour)
	return cache.providers
}

func fetchCatalog(ctx context.Context) ([]provider, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	request, err := http.NewRequestWithContext(ctx, http.MethodGet, catalogURL, http.NoBody)
	if err != nil {
		return nil, err
	}

	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return nil, err
	}
	defer func() { _ = response.Body.Close() }()

	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("ClearURLs catalog returned HTTP %d", response.StatusCode)
	}

	const maxCatalogBytes = 2 << 20
	return readCatalog(io.LimitReader(response.Body, maxCatalogBytes))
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
	decoder := json.NewDecoder(strings.NewReader(string(catalog.Providers)))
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
			decoder := json.NewDecoder(strings.NewReader(string(rawRule)))
			decoder.DisallowUnknownFields()
			if err := decoder.Decode(&rule); err == nil {
				explicit = append(explicit, rule)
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
		cleaned, redirected := cleanPass(providers, current)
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

func cleanPass(providers []provider, link string) (string, bool) {
	current := link
	for _, rules := range providers {
		if !rules.pattern.MatchString(current) || matches(rules.exceptions, current) {
			continue
		}
		if rules.complete {
			return link, false
		}
		if target := explicitTarget(rules.redirectRules, current); target != "" {
			return target, true
		}
		if target := redirectTarget(rules.redirections, current); target != "" {
			return target, true
		}

		for _, rule := range rules.rawRules {
			current = rule.ReplaceAllString(current, "")
		}
		current = stripParameters(current, rules.parameters)
	}

	if !validURL(current) {
		return link, false
	}
	return current, false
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

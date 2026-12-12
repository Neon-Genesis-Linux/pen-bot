package clearurls

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const exampleCatalog = `{
	"providers": {
		"shop": {
			"urlPattern": "^https?://shop[.]example/",
			"rules": ["campaign"],
			"rawRules": ["/ref=[^/?#]+"],
			"referralMarketing": ["affiliate"],
			"exceptions": ["/checkout"]
		},
		"redirect": {
			"urlPattern": "^https?://redirect[.]example/",
			"redirections": ["[?&]target=([^&]+)", "[?&]next=([^&]+)"],
			"redirectRules": [
				{
					"id": "redirect-next",
					"match": {"regex": "[?&]next=([^&]+)"},
					"preprocessors": [{"type": "urlDecode", "inputs": [1]}]
				},
				{
					"id": "redirect-host",
					"match": {"regex": "[?&]host=([^&]+)&q=([^&]+)"},
					"preprocessors": [
						{"type": "formDecode", "inputs": [2]},
						{"type": "urlEncode", "inputs": [2]}
					],
					"replacePattern": "§1§/search?q=§2§",
					"defaultScheme": "https"
				},
				{
					"id": "redirect-encode",
					"match": {"regex": "[?&]raw=([^&]+)"},
					"preprocessors": [{"type": "base64Encode", "inputs": [1]}],
					"replacePattern": "https://docs.example/?data=§1§"
				}
			]
		},
		"global": {
			"urlPattern": ".*",
			"rules": ["utm_[a-z]+"]
		}
	}
}`

func TestCleanURL(t *testing.T) {
	providers, err := readCatalog(strings.NewReader(exampleCatalog))
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name string
		link string
		want string
	}{
		{
			name: "provider and global rules preserve functional parameter encoding and order",
			link: "https://shop.example/item/ref=listing?z=a%2fb&utm_source=test&campaign=1&affiliate=42&z=b+c#details",
			want: "https://shop.example/item?z=a%2fb&z=b+c#details",
		},
		{
			name: "provider exception",
			link: "https://shop.example/checkout?campaign=needed",
			want: "https://shop.example/checkout?campaign=needed",
		},
		{
			name: "nested escape and literal plus in redirect",
			link: "https://redirect.example/?target=https%253A%252F%252Fshop.example%252Fitem%253Fq%253Da%2Bb%2526utm_source%253Dtest",
			want: "https://shop.example/item?q=a+b",
		},
		{
			name: "explicit redirect decodes once and keeps escaped paths",
			link: "https://redirect.example/?next=https%3A%2F%2Fshop.example%2Fa%252Fb",
			want: "https://shop.example/a%2Fb",
		},
		{
			name: "explicit redirect assembles and encodes captures",
			link: "https://redirect.example/?host=shop.example&q=tea+biscuits%2Bmore",
			want: "https://shop.example/search?q=tea%20biscuits%2Bmore",
		},
		{
			name: "explicit redirect base64 encodes a capture",
			link: "https://redirect.example/?raw=hello",
			want: "https://docs.example/?data=aGVsbG8=",
		},
		{
			name: "reject non HTTP redirect",
			link: "https://redirect.example/?target=javascript%3Aalert(1)",
			want: "https://redirect.example/?target=javascript%3Aalert(1)",
		},
		{
			name: "fragment route and query",
			link: "https://shop.example/#/item?campaign=1&id=2",
			want: "https://shop.example/#/item?id=2",
		},
		{
			name: "HTML ampersands",
			link: "https://shop.example/?a=1&amp;campaign=2&b=3",
			want: "https://shop.example/?a=1&b=3",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := cleanURL(providers, test.link); got != test.want {
				t.Errorf("cleanURL() = %q, want %q", got, test.want)
			}
		})
	}
}

func TestCleanedLinksPreservesLinkFormatting(t *testing.T) {
	providers, err := readCatalog(strings.NewReader(exampleCatalog))
	if err != nil {
		t.Fatal(err)
	}

	input := "See [item](https://shop.example/(item)?campaign=1), then <https://example.org/?utm_source=test>."
	want := []string{"https://shop.example/(item)", "https://example.org/"}
	if links := cleanedLinks(providers, input); !slices.Equal(links, want) {
		t.Errorf("cleaned links = %q, want %q", links, want)
	}
}

func TestCleanedLinksDeduplicates(t *testing.T) {
	providers, err := readCatalog(strings.NewReader(exampleCatalog))
	if err != nil {
		t.Fatal(err)
	}

	input := "https://example.org/?utm_source=test https://example.org/?utm_source=test https://shop.example/item?campaign=1"
	want := []string{"https://example.org/", "https://shop.example/item"}
	if links := cleanedLinks(providers, input); !slices.Equal(links, want) {
		t.Errorf("cleaned links = %q, want %q", links, want)
	}
}

func TestValidURL(t *testing.T) {
	for _, tc := range []struct {
		link string
		want bool
	}{
		{link: "https://example.com/path?q=1", want: true},
		{link: "http://example.com", want: true},
		{link: "https://user:pass@example.com/", want: false},
		{link: "javascript:alert(1)", want: false},
		{link: "https://exa mple.com/", want: false},
		{link: "https://example.com/\n", want: false},
	} {
		if got := validURL(tc.link); got != tc.want {
			t.Errorf("validURL(%q) = %v, want %v", tc.link, got, tc.want)
		}
	}
}

func TestCompleteProviderLeavesLinkUntouched(t *testing.T) {
	providers, err := readCatalog(strings.NewReader(`{"providers":{
		"redirect":{"urlPattern":"^https://redirect[.]example/","redirections":["^https://redirect[.]example/[?]target=(.+)$"]},
		"ads":{"urlPattern":"^https://ads[.]example/","completeProvider":true},
		"later":{"urlPattern":".*","rules":["utm"]}
	}}`))
	if err != nil {
		t.Fatal(err)
	}
	link := "https://redirect.example/?target=https%3A%2F%2Fads.example%2F%3Futm_source%3Dx"
	if got := cleanURL(providers, link); got != link {
		t.Fatalf("cleanURL(%q) = %q, want the original", link, got)
	}
}

func TestCleanURLStopsRedirectCycle(t *testing.T) {
	providers, err := readCatalog(strings.NewReader(`{"providers":{
		"loop":{"urlPattern":"^https://loop[.]example/","redirections":["^(https://loop[.]example/)$"]}
	}}`))
	if err != nil {
		t.Fatal(err)
	}
	link := "https://loop.example/"
	if got := cleanURL(providers, link); got != link {
		t.Fatalf("cleanURL(%q) = %q, want the original", link, got)
	}
}

func TestFetchCatalogFrom(t *testing.T) {
	for _, tc := range []struct {
		name    string
		handler http.HandlerFunc
		want    int
		wantErr string
	}{
		{
			name: "ok",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(exampleCatalog))
			},
			want: 3,
		},
		{
			name: "status",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				http.Error(w, "down", http.StatusServiceUnavailable)
			},
			wantErr: "503",
		},
		{
			name: "invalid body",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte("not json"))
			},
			wantErr: "invalid",
		},
		{
			name: "too large",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(strings.Repeat("x", maxCatalogBytes+1)))
			},
			wantErr: "exceeds",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(tc.handler)
			t.Cleanup(server.Close)

			providers, err := fetchCatalogFrom(t.Context(), server.Client(), server.URL)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error = %v, want one containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil || len(providers) != tc.want {
				t.Fatalf("providers = %d, err = %v; want %d", len(providers), err, tc.want)
			}
		})
	}
}

func TestFetchCatalogFromStopsOnCancel(t *testing.T) {
	started := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
	}))
	t.Cleanup(server.Close)

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		_, err := fetchCatalogFrom(ctx, server.Client(), server.URL)
		done <- err
	}()
	<-started
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("fetch succeeded after cancellation")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("fetch did not stop after cancellation")
	}
}

func TestCatalogCacheServesStaleWhileRefreshing(t *testing.T) {
	now := time.Unix(1000, 0)
	started := make(chan struct{})
	release := make(chan struct{})
	var fetches atomic.Int32
	cache := &catalogCache{
		providers:   []provider{{}},
		nextRefresh: now,
		now:         func() time.Time { return now },
		fetch: func(context.Context) ([]provider, error) {
			fetches.Add(1)
			close(started)
			<-release
			return []provider{{}, {}}, nil
		},
	}

	first := make(chan []provider, 1)
	go func() { first <- cache.get(t.Context()) }()
	<-started

	second := make(chan []provider, 1)
	go func() { second <- cache.get(t.Context()) }()
	select {
	case got := <-second:
		if len(got) != 1 {
			t.Fatalf("stale read = %d providers, want the cached one", len(got))
		}
	case <-time.After(2 * time.Second):
		t.Fatal("second caller waited for the refresh")
	}

	close(release)
	if got := <-first; len(got) != 2 {
		t.Fatalf("refreshing caller = %d providers, want the refreshed catalog", len(got))
	}
	if fetches.Load() != 1 {
		t.Fatalf("fetched %d times, want 1", fetches.Load())
	}
}

func TestCatalogCacheWaitsWithoutProviders(t *testing.T) {
	now := time.Unix(1000, 0)
	started := make(chan struct{})
	release := make(chan struct{})
	cache := &catalogCache{
		nextRefresh: now,
		now:         func() time.Time { return now },
		fetch: func(context.Context) ([]provider, error) {
			close(started)
			<-release
			return []provider{{}}, nil
		},
	}

	first := make(chan []provider, 1)
	go func() { first <- cache.get(t.Context()) }()
	<-started

	second := make(chan []provider, 1)
	secondStarted := make(chan struct{})
	go func() {
		close(secondStarted)
		second <- cache.get(t.Context())
	}()
	<-secondStarted
	select {
	case got := <-second:
		t.Fatalf("second caller returned %d providers before the first fetch", len(got))
	case <-time.After(10 * time.Millisecond):
	}

	close(release)
	if got := <-first; len(got) != 1 {
		t.Fatalf("first caller = %d providers", len(got))
	}
	if got := <-second; len(got) != 1 {
		t.Fatalf("second caller = %d providers", len(got))
	}
}

func TestCatalogCacheRefreshAndRetry(t *testing.T) {
	discardLogs(t)
	now := time.Unix(1000, 0)
	fetches := 0
	cache := &catalogCache{
		now: func() time.Time { return now },
		fetch: func(context.Context) ([]provider, error) {
			fetches++
			return []provider{{}}, nil
		},
	}

	if got := cache.get(t.Context()); len(got) != 1 || fetches != 1 {
		t.Fatalf("first get = %d providers, %d fetches", len(got), fetches)
	}
	cache.get(t.Context())
	if fetches != 1 {
		t.Fatalf("cached get fetched %d times", fetches)
	}

	now = now.Add(catalogRefresh)
	cache.get(t.Context())
	if fetches != 2 {
		t.Fatalf("expired get fetched %d times", fetches)
	}

	cache.fetch = func(context.Context) ([]provider, error) {
		fetches++
		return nil, errors.New("catalog offline")
	}
	now = now.Add(catalogRefresh)
	if got := cache.get(t.Context()); len(got) != 1 || fetches != 3 {
		t.Fatalf("failed refresh = %d providers, %d fetches", len(got), fetches)
	}
	now = now.Add(catalogRetry - time.Second)
	cache.get(t.Context())
	if fetches != 3 {
		t.Fatalf("retry backoff fetched %d times", fetches)
	}
	now = now.Add(time.Second)
	cache.get(t.Context())
	if fetches != 4 {
		t.Fatalf("retry after backoff fetched %d times", fetches)
	}
}

func discardLogs(t *testing.T) {
	t.Helper()
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.DiscardHandler))
	t.Cleanup(func() { slog.SetDefault(previous) })
}

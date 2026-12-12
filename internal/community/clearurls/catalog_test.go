package clearurls

import (
	"context"
	"errors"
	"slices"
	"strings"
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
		"ads":{"urlPattern":"^https://ads[.]example/","completeProvider":true,"rules":["utm"]}
	}}`))
	if err != nil {
		t.Fatal(err)
	}
	link := "https://ads.example/?utm_source=x"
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

func TestCatalogCacheRefreshAndRetry(t *testing.T) {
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

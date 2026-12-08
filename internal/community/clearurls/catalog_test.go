// internal/community/clearurls/catalog_test.go

package clearurls

import (
	"strings"
	"testing"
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

func TestCleanMessagePreservesLinkFormatting(t *testing.T) {
	providers, err := readCatalog(strings.NewReader(exampleCatalog))
	if err != nil {
		t.Fatal(err)
	}

	input := "See [item](https://shop.example/(item)?campaign=1), then <https://example.org/?utm_source=test>."
	want := "See [item](https://shop.example/(item)), then <https://example.org/>."
	content, links := cleanMessage(providers, input)
	if content != want {
		t.Errorf("cleaned message = %q, want %q", content, want)
	}
	if len(links) != 2 || links[0] != "https://shop.example/(item)" || links[1] != "https://example.org/" {
		t.Errorf("unexpected links: %q", links)
	}
}

package community

import "testing"

func TestXkcdInfoURL(t *testing.T) {
	for _, tc := range []struct {
		comic string
		want  string
	}{
		{comic: "", want: "https://xkcd.com/info.0.json"},
		{comic: "42", want: "https://xkcd.com/42/info.0.json"},
	} {
		if got := xkcdInfoURL(tc.comic); got != tc.want {
			t.Errorf("xkcdInfoURL(%q) = %q, want %q", tc.comic, got, tc.want)
		}
	}
}

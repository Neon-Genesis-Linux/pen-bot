package community

import (
	"strings"
	"testing"
	"unicode/utf16"
)

func TestTruncateDescription(t *testing.T) {
	ascii := strings.Repeat("a", 4096)
	emoji := strings.Repeat("🐟", 2048)
	for _, tc := range []struct{ input, want string }{
		{"", ""},
		{"hello", "hello"},
		{ascii, ascii},
		{ascii + "b", ascii[:4095] + "…"},
		{emoji, emoji},
		{emoji + "b", strings.Repeat("🐟", 2047) + "…"},
		{ascii[:4095] + "🐟", ascii[:4095] + "…"},
	} {
		got := truncateDescription(tc.input)
		if got != tc.want || len(utf16.Encode([]rune(got))) > 4096 {
			t.Errorf("incorrect prefix or length for %d input bytes", len(tc.input))
		}
	}
}

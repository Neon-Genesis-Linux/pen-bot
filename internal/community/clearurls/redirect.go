package clearurls

import (
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

type redirectRule struct {
	ID    string `json:"id"`
	Match struct {
		Regex         string `json:"regex"`
		CaseSensitive *bool  `json:"caseSensitive"`
	} `json:"match"`
	Preprocessors  []captureTransform `json:"preprocessors"`
	ReplacePattern string             `json:"replacePattern"`
	DefaultScheme  string             `json:"defaultScheme"`
}

type captureTransform struct {
	Type   string         `json:"type"`
	Inputs jsonCaptureIDs `json:"inputs"`
}

type jsonCaptureIDs struct {
	all     bool
	numbers []int
}

type compiledRedirect struct {
	rule    redirectRule
	pattern *regexp.Regexp
}

var (
	captureReference = regexp.MustCompile("§[0-9]+§")
	schemePrefix     = regexp.MustCompile("^[a-zA-Z][a-zA-Z0-9+.-]*://")
	redirectID       = regexp.MustCompile("^[a-z0-9_-]+$")
)

func compileRedirects(explicit []redirectRule, legacy []string) ([]compiledRedirect, []*regexp.Regexp) {
	compiled := make([]compiledRedirect, 0, len(explicit))
	seenIDs := make(map[string]bool)
	seenPatterns := make(map[string]bool)
	for _, rule := range explicit {
		if !redirectID.MatchString(rule.ID) || seenIDs[rule.ID] || rule.Match.Regex == "" ||
			len(rule.Preprocessors) > 16 {
			slog.Debug("skipping ClearURLs redirect rule", "id", rule.ID)
			continue
		}
		if rule.DefaultScheme != "" && rule.DefaultScheme != "http" && rule.DefaultScheme != "https" {
			slog.Debug("skipping ClearURLs redirect rule", "id", rule.ID, "default_scheme", rule.DefaultScheme)
			continue
		}

		pattern := rule.Match.Regex
		if rule.Match.CaseSensitive != nil && !*rule.Match.CaseSensitive {
			pattern = "(?i)" + pattern
		}
		regex, err := regexp.Compile(pattern)
		if err != nil {
			slog.Debug("skipping ClearURLs redirect rule", "id", rule.ID, "error", err)
			continue
		}
		if !validTransforms(rule.Preprocessors, regex.NumSubexp()) {
			slog.Debug("skipping ClearURLs redirect rule", "id", rule.ID, "reason", "unsupported preprocessor")
			continue
		}

		compiled = append(compiled, compiledRedirect{rule: rule, pattern: regex})
		seenIDs[rule.ID] = true
		seenPatterns[rule.Match.Regex] = true
	}

	remaining := make([]string, 0, len(legacy))
	for _, pattern := range legacy {
		if !seenPatterns[pattern] {
			remaining = append(remaining, pattern)
		}
	}
	return compiled, compilePatterns(remaining, false)
}

func validTransforms(transforms []captureTransform, groups int) bool {
	for _, transform := range transforms {
		switch transform.Type {
		case "urlDecode", "formDecode", "base64Decode", "base64UrlDecode", "urlEncode", "base64Encode":
		default:
			return false
		}

		if transform.Inputs.all {
			continue
		}
		if len(transform.Inputs.numbers) == 0 {
			return false
		}
		seen := make(map[int]bool)
		for _, number := range transform.Inputs.numbers {
			if number < 1 || number > groups || seen[number] {
				return false
			}
			seen[number] = true
		}
	}
	return true
}

func explicitTarget(rules []compiledRedirect, link string) string {
	for _, rule := range rules {
		if target := rule.target(link); target != "" {
			return target
		}
	}
	return ""
}

func (redirect compiledRedirect) target(link string) string {
	positions := redirect.pattern.FindStringSubmatchIndex(link)
	if len(positions) < 4 {
		return ""
	}

	captures := make(map[int]string)
	for group := 1; group < len(positions)/2; group++ {
		start, end := positions[2*group], positions[2*group+1]
		if start < 0 {
			continue
		}
		capture := link[start:end]
		if strings.ContainsFunc(capture, unicode.IsControl) {
			return ""
		}
		captures[group] = capture
	}

	for _, transform := range redirect.rule.Preprocessors {
		for group, capture := range captures {
			if !transform.Inputs.contains(group) {
				continue
			}
			value, err := transformCapture(transform.Type, capture)
			if err != nil || !utf8.ValidString(value) || strings.ContainsFunc(value, unicode.IsControl) {
				return ""
			}
			captures[group] = value
		}
	}

	template := redirect.rule.ReplacePattern
	if template == "" {
		template = "§1§"
	}
	missingCapture := false
	target := captureReference.ReplaceAllStringFunc(template, func(reference string) string {
		group, err := strconv.Atoi(strings.Trim(reference, "§"))
		value, found := captures[group]
		missingCapture = missingCapture || err != nil || !found
		return value
	})
	if missingCapture {
		return ""
	}

	scheme := redirect.rule.DefaultScheme
	if scheme != "" && (strings.HasPrefix(target, "//") || !schemePrefix.MatchString(target)) {
		target = scheme + "://" + strings.TrimPrefix(target, "//")
	}
	if validURL(target) {
		return target
	}
	return ""
}

func transformCapture(operation, capture string) (string, error) {
	switch operation {
	case "urlDecode":
		return url.PathUnescape(capture)
	case "formDecode":
		return url.QueryUnescape(capture)
	case "base64Decode":
		return decodeCapture(base64.StdEncoding, capture)
	case "base64UrlDecode":
		encoding := base64.URLEncoding
		if !strings.Contains(capture, "=") {
			encoding = base64.RawURLEncoding
		}
		return decodeCapture(encoding, capture)
	case "urlEncode":
		escaped := url.QueryEscape(capture)
		return strings.NewReplacer(
			"+", "%20",
			"%21", "!",
			"%27", "'",
			"%28", "(",
			"%29", ")",
			"%2A", "*",
		).Replace(escaped), nil
	case "base64Encode":
		return base64.StdEncoding.EncodeToString([]byte(capture)), nil
	default:
		return "", strconv.ErrSyntax
	}
}

func decodeCapture(encoding *base64.Encoding, capture string) (string, error) {
	decoded, err := encoding.Strict().DecodeString(capture)
	if err != nil || encoding.EncodeToString(decoded) != capture {
		return "", strconv.ErrSyntax
	}
	return string(decoded), nil
}

func (ids jsonCaptureIDs) contains(group int) bool {
	if ids.all {
		return true
	}
	for _, number := range ids.numbers {
		if number == group {
			return true
		}
	}
	return false
}

func (ids *jsonCaptureIDs) UnmarshalJSON(data []byte) error {
	if string(data) == `"all"` {
		ids.all = true
		return nil
	}
	return json.Unmarshal(data, &ids.numbers)
}

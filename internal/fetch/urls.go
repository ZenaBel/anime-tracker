package fetch

import (
	"net/url"
	"strings"
)

// ExtractURLs returns the whitespace-separated http(s) URLs found in text,
// in order — what's worth pre-filling from a clipboard that may hold
// anything. Non-URL words are ignored.
func ExtractURLs(text string) []string {
	var out []string
	for _, w := range strings.Fields(text) {
		lw := strings.ToLower(w)
		if !strings.HasPrefix(lw, "http://") && !strings.HasPrefix(lw, "https://") {
			continue
		}
		if u, err := url.Parse(w); err == nil && u.Host != "" {
			out = append(out, w)
		}
	}
	return out
}

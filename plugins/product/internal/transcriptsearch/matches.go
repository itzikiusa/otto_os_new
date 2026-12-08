// Package transcriptsearch counts literal matches in saved Product transcripts.
package transcriptsearch

import (
	"errors"
	"strings"
	"unicode/utf8"
)

const MaxText = 1 << 20

// Count scans non-overlapping matches until the authorized page's remaining
// budget is exhausted. The host supplies the query in its native lowercase
// form, and applies the same Unicode rules to non-ASCII document text.
func Count(text, needle string, folded bool, budget int) (int, error) {
	if len(text) > MaxText || len(needle) == 0 || len(needle) > 8192 || budget < 1 || budget > 5000 {
		return 0, errors.New("invalid transcript search input")
	}
	if !folded {
		for i := range len(text) {
			if text[i] >= utf8.RuneSelf {
				return 0, errors.New("Unicode transcript search requires native case folding")
			}
		}
		text = strings.ToLower(text)
	}
	var count int
	for count < budget {
		index := strings.Index(text, needle)
		if index < 0 {
			break
		}
		count++
		text = text[index+len(needle):]
	}
	return count, nil
}

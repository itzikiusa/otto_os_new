// Package hostfold supplies the frozen daemon fold knobs to disk and live reads.
package hostfold

import (
	"otto/internal/transcript"
	"otto/internal/usage/pricing"
	"strings"
)

func ImageStore(root string, p transcript.Provider, path string) *transcript.ImageStore {
	key := "unknown"
	if id := transcript.SessionIDFromName(p, path); id != nil {
		var safe strings.Builder
		for _, c := range *id {
			if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' {
				safe.WriteRune(c)
			}
		}
		if safe.Len() > 0 {
			key = safe.String()
		}
	}
	return transcript.NewImageStore(transcript.JoinPath(root, "transcripts", key, "img"))
}
func Options(root string, p transcript.Provider, path string) transcript.FoldOpts {
	return transcript.FoldOpts{Images: ImageStore(root, p, path), Price: pricing.EstimateCost}
}

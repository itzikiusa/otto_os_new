package daemon

import (
	"context"
	"github.com/gin-gonic/gin"
	"net/http"
	"strings"
)

type ginTemplateProbeKey struct{}
type ginTemplateProbe struct{ pattern string }

// This must stay the FIRST Gin middleware branch. A metadata probe performs
// only Gin's original path selection, never auth, body parsing or an action.
func captureGinTemplateProbe(c *gin.Context) bool {
	probe, _ := c.Request.Context().Value(ginTemplateProbeKey{}).(*ginTemplateProbe)
	if probe == nil {
		return false
	}
	probe.pattern = c.FullPath()
	c.Abort()
	return true
}

type ginProbeWriter struct{ header http.Header }

func (w *ginProbeWriter) Header() http.Header       { return w.header }
func (*ginProbeWriter) Write(p []byte) (int, error) { return len(p), nil }
func (*ginProbeWriter) WriteHeader(int)             {}

// Gin has already established405 and computed Allow from its real method
// trees. Capture those trees' actual FullPaths with bounded selection-only
// probes. The original request/body/writer and NoMethod response are retained.
func ginMethodTemplate(router *gin.Engine, c *gin.Context) string {
	best, rank := "", ""
	seen := make(map[string]bool)
	for _, method := range strings.Split(c.Writer.Header().Get("Allow"), ",") {
		method = strings.TrimSpace(method)
		if method == "" || seen[method] {
			continue
		}
		seen[method] = true
		result := &ginTemplateProbe{}
		probe := c.Request.Clone(context.WithValue(c.Request.Context(), ginTemplateProbeKey{}, result))
		probe.Method = method
		// No ownership or read/close of the caller's original body is permitted.
		probe.Body = http.NoBody
		probe.GetBody = nil
		probe.ContentLength = 0
		router.ServeHTTP(&ginProbeWriter{header: make(http.Header)}, probe)
		if result.pattern == "" {
			continue
		}
		candidateRank := ginTemplateRank(result.pattern)
		if best == "" || candidateRank > rank {
			best, rank = result.pattern, candidateRank
		}
	}
	return best
}

// Axum's path matcher chooses static segments before parameters before a
// catchall. Rank ONLY templates positively selected by Gin for this path;
// this does not match URLs or create a second routing table.
func ginTemplateRank(pattern string) string {
	var rank strings.Builder
	for _, part := range strings.Split(pattern, "/") {
		switch {
		case strings.HasPrefix(part, "*"):
			rank.WriteByte('0')
		case strings.HasPrefix(part, ":"):
			rank.WriteByte('1')
		default:
			rank.WriteByte('2')
		}
	}
	return rank.String()
}

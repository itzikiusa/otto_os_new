package daemon

import "otto/internal/auth"

// Construction rollback and proved application Close share this final owner
// order. The caller retains responsibility for the preceding runtime/ingress
// joins; this helper adds no cancellation, retry policy or join deadline.
func closeApplicationFoundation(events func(), cache *auth.Cache, assets func()) {
	if events != nil {
		events()
	}
	if cache != nil {
		cache.Close()
	}
	if assets != nil {
		assets()
	}
}

// Package capability is the shared source room/game capability primitive.
package capability

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"net/http"
	"otto/internal/core"
	"strings"
	"time"
)

const TokenLen = 43

type Digest [32]byte

func Of(token string) Digest               { return sha256.Sum256([]byte(token)) }
func (d Digest) Equal(other Digest) bool   { return subtle.ConstantTimeCompare(d[:], other[:]) == 1 }
func (d Digest) Matches(token string) bool { return WellFormed(token) && d.Equal(Of(token)) }

// WellFormed deliberately checks byte length only, as source does.
func WellFormed(token string) bool { return len(token) == TokenLen }
func Issue() (string, Digest, error) {
	var b [32]byte
	if _, e := rand.Read(b[:]); e != nil {
		return "", Digest{}, core.Error{Kind: core.Internal, Detail: "could not issue room capability"}
	}
	s := base64.RawURLEncoding.EncodeToString(b[:])
	return s, Of(s), nil
}
func SocketToken(h http.Header, protocol string) (string, error) {
	values := h.Values("Sec-WebSocket-Protocol")
	if len(values) != 1 {
		return "", core.Error{Kind: core.Unauthorized}
	}
	for _, b := range []byte(values[0]) {
		if (b < 32 && b != '\t') || b > 126 {
			return "", core.Error{Kind: core.Unauthorized}
		}
	}
	parts := strings.Split(values[0], ",")
	if len(parts) != 2 || strings.TrimSpace(parts[0]) != protocol || !WellFormed(strings.TrimSpace(parts[1])) {
		return "", core.Error{Kind: core.Unauthorized}
	}
	return strings.TrimSpace(parts[1]), nil
}

// Bucket is owned by a room lock, rather than independently synchronized.
type Bucket struct {
	tokens float64
	at     time.Time
}

func NewBucket(now time.Time, burst float64) Bucket { return Bucket{burst, now} }
func (b *Bucket) TakeAt(now time.Time, perSecond, burst float64, message string) error {
	elapsed := now.Sub(b.at).Seconds()
	if elapsed < 0 {
		elapsed = 0
	}
	b.tokens = min(burst, b.tokens+elapsed*perSecond)
	b.at = now
	if b.tokens < 1 {
		return core.Error{Kind: core.Conflict, Detail: message}
	}
	b.tokens--
	return nil
}

package memory

import (
	"context"
	"testing"
)

// Source remote.rs forwards reqwest Error's Display. IntoUrl parsing errors
// become Kind::Builder without an attached URL (reqwest 0.13.5 into_url.rs:48,
// error.rs::builder/Display), so malformed URL contents are not reflected.
func TestReviewRemoteMemoryMalformedURLBuilderErrorPrivacy(t *testing.T) {
	c := NewRemoteClient("http://[private-review-url-sentinel", "private-review-bearer")
	defer c.Close()
	_, e := c.Get(context.Background(), "ws", "m")
	if e == nil || e.Error() != "upstream: remote memory: builder error" {
		t.Fatalf("source opaque malformed-URL builder diagnostic not preserved: %v", e)
	}
}

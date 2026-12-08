package browserlive

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

func pausedForSource(method string, rt *string) Paused {
	p := map[string]any{"requestId": "r1", "frameId": "F", "request": map[string]any{"url": "https://example.com/x?token=1", "method": method}}
	if rt != nil {
		p["resourceType"] = *rt
	}
	v, ok := ParsePaused(p)
	if !ok {
		panic("source paused fixture")
	}
	return v
}
func TestSourcePausedEvents(t *testing.T) {
	p := pausedForSource("post", sp("Document"))
	eq(t, p.RequestID, "r1")
	eq(t, p.Method, "POST")
	eq(t, p.FrameID, sp("F"))
	_, ok := ParsePaused(map[string]any{"request": map[string]any{}})
	yes(t, !ok)
}
func TestSourceBlockedDocumentFlags(t *testing.T) {
	eq(t, Decide(false, pausedForSource("GET", sp("Document")), true, false), Decision{Kind: Fail, Document: true})
	eq(t, Decide(false, pausedForSource("GET", sp("Image")), true, false), Decision{Kind: Fail})
	eq(t, Decide(false, pausedForSource("GET", nil), false, false), Decision{Kind: Fail, Document: true})
}
func TestSourceOutwardMainAgentOnly(t *testing.T) {
	p := pausedForSource("POST", sp("Document"))
	eq(t, Decide(true, p, true, true), Decision{Kind: HoldOutward})
	eq(t, Decide(true, p, true, false), Decision{Kind: Continue})
	eq(t, Decide(true, p, false, true), Decision{Kind: Continue})
	eq(t, Decide(true, pausedForSource("POST", sp("XHR")), true, true), Decision{Kind: Continue})
	eq(t, Decide(true, pausedForSource("GET", sp("Document")), true, true), Decision{Kind: Continue})
}
func TestSourceOriginPrivacy(t *testing.T) {
	eq(t, OriginKey("https://a.example/x?y"), "https://a.example:443")
	eq(t, DisplayOrigin("https://a.example:8443/x?y"), "https://a.example:8443")
	eq(t, HostOf("https://a.example/secret?token=1"), "a.example")
	eq(t, HostOf("nonsense"), "")
}
func TestSourceVerdictExpiry(t *testing.T) {
	n := time.Unix(10, 0)
	c := VerdictCache{}
	c.Insert("k", true, n)
	v, ok := c.Get("k", n.Add(5*time.Second))
	yes(t, ok && v)
	_, ok = c.Get("k", n.Add(VerdictTTL+time.Second))
	yes(t, !ok)
}
func TestSourceVettingNoDialTargets(t *testing.T) {
	c := NewVerdictCache(nil)
	ctx := context.Background()
	for _, u := range []string{"http://127.0.0.1:7700/api/v1/sessions", "http://169.254.169.254/latest/meta-data/", "file:///etc/passwd"} {
		yes(t, !c.Vet(ctx, u))
	}
	yes(t, c.Vet(ctx, "https://8.8.8.8/"))
	yes(t, c.Vet(ctx, "data:text/plain,hi"))
	yes(t, !c.Vet(ctx, "http://127.0.0.1:7700/other"))
}
func TestSourceOutwardTitle(t *testing.T) {
	a := OutwardAction{WorkspaceID: "w", TabID: "t", OwnerID: "u", PageOrigin: "https://shop.example", PageTitle: "Cart", Method: "POST", TargetHost: "pay.example"}
	eq(t, a.Title(), "Browser: submit a form to pay.example from https://shop.example")
}
func TestExtraStrictInternalTagAndOrdinaryActionEnums(t *testing.T) {
	for _, s := range []string{`{"type":{"ack":null},"seq":1}`, `{"type":["ack"],"seq":1}`, `{"type":"ack","seq":null}`, `{"type":"ack","seq":1,"seq":2}`, `{"type":"mouse","action":"down","x":0}`, `{"type":"key","action":"down","text":3}`} {
		_, e := ParseClientMsg(s)
		if e == nil {
			t.Fatal("accepted malformed source variant", s)
		}
	}
	m, e := ParseClientMsg(`{"type":"mouse","action":{"down":null},"x":0,"y":0}`)
	eq(t, e, nil)
	eq(t, m.Action, "down")
	eq(t, m.Button, ButtonNone)
}
func TestExtraVerdictCapacityAndBoundary(t *testing.T) {
	n := time.Unix(10, 0)
	c := VerdictCache{}
	for i := 0; i < 1024; i++ {
		c.Insert(fmt.Sprint(i), i%2 == 0, n)
	}
	_, ok := c.Get("0", n.Add(VerdictTTL))
	yes(t, !ok)
	c.Insert("1024", true, n)
	_, ok = c.Get("0", n)
	yes(t, !ok)
	v, ok := c.Get("1024", n)
	yes(t, ok && v)
	count := 0
	c = *NewVerdictCache(func(context.Context, string) bool { count++; return true })
	yes(t, c.Vet(context.Background(), "https://example.test/a"))
	yes(t, c.Vet(context.Background(), "https://example.test/b"))
	eq(t, count, 1)
}
func TestExtraUnicodeLimitsAndPrivacy(t *testing.T) {
	c := InsertText(strings.Repeat("界", MaxPasteChars+1))
	eq(t, len([]rune(c.Params["text"].(string))), MaxPasteChars)
	m := Key(KeyDown, strings.Repeat("界", 40), "KeyA", sp(strings.Repeat("界", 30)), nil, 9, false, 0)
	eq(t, len([]rune(m.Params["key"].(string))), 32)
	eq(t, len([]rune(m.Params["text"].(string))), 16)
	eq(t, m.Params["location"], uint32(3))
	p := pausedForSource("påst", nil)
	eq(t, p.Method, "PåST")
	eq(t, DisplayOrigin("data:text/plain,secret"), "null")
	eq(t, DisplayOrigin("blob:https://example.com/private"), "https://example.com")
}
func TestExtraNoopHooksDeny(t *testing.T) {
	h := NoopHooks{}
	_, e := h.RequestApproval(context.Background(), OutwardAction{})
	yes(t, e != nil && e.Error() == "no approval queue")
	v := h.AwaitApproval(context.Background(), "x", time.Second)
	yes(t, v != nil && !*v)
	h.Audit(context.Background(), LiveAudit{})
	h.SessionChanged(LiveSessionInfo{})
	h.InstallProgress(InstallJob{})
}

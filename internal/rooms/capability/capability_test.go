package capability

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestIssuedTokensAreUniqueWellFormedAndMatchOnlyTheirDigest(t *testing.T) {
	a, da, e := Issue()
	if e != nil {
		t.Fatal(e)
	}
	b, db, e := Issue()
	if e != nil {
		t.Fatal(e)
	}
	if a == b || !WellFormed(a) || !WellFormed(b) || !da.Matches(a) || da.Matches(b) || !db.Matches(b) || da != Of(a) {
		t.Fatal("capability isolation")
	}
}
func TestDigestCompareFoldsEveryByte(t *testing.T) {
	base := Digest{}
	for i := range base {
		base[i] = 7
	}
	for _, i := range []int{0, 15, 31} {
		other := base
		other[i] ^= 1
		if base.Equal(other) {
			t.Fatal(i)
		}
	}
	if !base.Equal(base) {
		t.Fatal("equality")
	}
}
func TestMalformedTokensNeverMatch(t *testing.T) {
	token, d, e := Issue()
	if e != nil {
		t.Fatal(e)
	}
	for _, v := range []string{"", token[:42], token + "x"} {
		if d.Matches(v) {
			t.Fatal("bad shape")
		}
	}
	if !WellFormed(strings.Repeat("!", 43)) {
		t.Fatal("source checks length only")
	}
}
func TestTokenBucketSpendsBurstThenRefillsAtRate(t *testing.T) {
	start := time.Now()
	b := NewBucket(start, 2)
	for i := 0; i < 2; i++ {
		if e := b.TakeAt(start, 1, 2, "slow down"); e != nil {
			t.Fatal(e)
		}
	}
	if b.TakeAt(start, 1, 2, "slow down") == nil || b.TakeAt(start.Add(500*time.Millisecond), 1, 2, "slow down") == nil {
		t.Fatal("spent bucket")
	}
	if e := b.TakeAt(start.Add(1100*time.Millisecond), 1, 2, "slow down"); e != nil {
		t.Fatal(e)
	}
	idle := start.Add(time.Minute)
	for i := 0; i < 2; i++ {
		if e := b.TakeAt(idle, 1, 2, "slow down"); e != nil {
			t.Fatal(e)
		}
	}
	if b.TakeAt(idle, 1, 2, "slow down") == nil {
		t.Fatal("burst cap")
	}
}
func TestSocketTokenRequiresExactProtocolPair(t *testing.T) {
	token := strings.Repeat("a", 43)
	for _, h := range []http.Header{{}, {"Authorization": {"Bearer owner"}}, {"Sec-Websocket-Protocol": {"otto-room, abc"}}, {"Sec-Websocket-Protocol": {"otto-game, " + token}}, {"Sec-Websocket-Protocol": {"otto-room, " + token + ", extra"}}, {"Sec-Websocket-Protocol": {"otto-room, " + token, "extra"}}} {
		if _, e := SocketToken(h, "otto-room"); e == nil {
			t.Fatal("invalid protocol accepted")
		}
	}
	h := http.Header{"Sec-Websocket-Protocol": {"otto-room, " + token}}
	if got, e := SocketToken(h, "otto-room"); e != nil || got != token {
		t.Fatal("valid pair")
	}
}

func TestSubprotocolAllowsSourceVisibleAsciiTabButNotOtherControls(t *testing.T) {
	token := strings.Repeat("a", TokenLen)
	h := http.Header{"Sec-Websocket-Protocol": {"\totto-game\t,\t" + token + "\t"}}
	if got, e := SocketToken(h, "otto-game"); e != nil || got != token {
		t.Fatal("http1.5 HeaderValue.to_str allows HTAB; source trim removes it", e)
	}
	h.Set("Sec-WebSocket-Protocol", "otto-game, "+token+"\n")
	if _, e := SocketToken(h, "otto-game"); e == nil {
		t.Fatal("nonvisible control accepted")
	}
}

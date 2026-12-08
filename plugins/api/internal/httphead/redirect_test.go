package httphead

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
)

func TestSavedGETProposesOnlyHostReadmittedRedirect(t *testing.T) {
	var first, followed, escaped atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		escaped.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(other.Close)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/start":
			first.Add(1)
			w.Header().Set("Location", "/next%20step?x=a%2Fb")
			w.Header().Set("Set-Cookie", "redirect_cookie=early; Path=/")
			w.WriteHeader(http.StatusTemporaryRedirect)
		case "/cross":
			w.Header().Set("Location", other.URL+"/must-not-arrive")
			w.WriteHeader(http.StatusTemporaryRedirect)
			_, _ = io.WriteString(w, "original redirect body")
		case "/next step":
			followed.Add(1)
			w.Header().Set("X-Witness", r.Header.Get("Cookie"))
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(server.Close)
	worker := binaryTestWorker(t)

	type metadata struct {
		head
		RedirectPath string `json:"redirect_path"`
	}
	start := fixtureGetFrame(server.URL+"/start", 1, 1500)
	start["redirect_hint"] = true
	worker.send(start)
	original := decodeGetReply[metadata](t, worker.reply(t))
	if original.Status != http.StatusTemporaryRedirect || original.RedirectPath != "/next%20step?x=a%2Fb" {
		t.Fatalf("expected an exact same-origin redirect path proposal, got %+v", original)
	}
	var cookie string
	for _, row := range original.Headers {
		if row.Key == "set-cookie" {
			cookie = string(row.Value)
		}
	}
	if cookie != "redirect_cookie=early; Path=/" || first.Load() != 1 || followed.Load() != 0 {
		t.Fatalf("redirect was attempted before the host could apply cookies: %q, %d, %d", cookie, first.Load(), followed.Load())
	}
	worker.send(map[string]any{"operation": "get_close", "id": 2, "stream_id": 1})
	decodeGetReply[map[string]bool](t, worker.reply(t))

	// The independently prepared follow-up is the only frame allowed to send.
	next := fixtureGetFrame(server.URL+original.RedirectPath, 3, 1500)
	next["headers"] = []requestHeader{{Key: "Cookie", Value: "redirect_cookie=early"}}
	worker.send(next)
	target := decodeGetReply[head](t, worker.reply(t))
	if target.Status != http.StatusNoContent || followed.Load() != 1 {
		t.Fatalf("expected one approved redirect follow-up: %+v (%d)", target, followed.Load())
	}
	if !hasRedirectWitness(target.Headers) {
		t.Fatalf("the follow-up lost the cookie: %+v", target)
	}
	worker.send(map[string]any{"operation": "get_close", "id": 4, "stream_id": 3})
	decodeGetReply[map[string]bool](t, worker.reply(t))

	cross := fixtureGetFrame(server.URL+"/cross", 5, 1500)
	cross["headers"] = []requestHeader{{Key: "X-Fixture-Key", Value: "synthetic"}}
	cross["redirect_hint"] = true
	worker.send(cross)
	denied := decodeGetReply[metadata](t, worker.reply(t))
	if denied.Status != http.StatusTemporaryRedirect || denied.RedirectPath != "" || escaped.Load() != 0 {
		t.Fatalf("a cross-origin destination gained a redirect proposal: %+v", denied)
	}
	worker.send(map[string]any{"operation": "get_body", "stream_id": 5, "id": 6, "max_bytes": 128})
	var bytes []byte
	for packet := worker.packet(t, 6); packet != nil; packet = worker.packet(t, 6) {
		bytes = append(bytes, packet...)
	}
	terminal := decodeGetReply[getEnd](t, worker.reply(t))
	if string(bytes) != "original redirect body" || !terminal.Done || terminal.Capped || escaped.Load() != 0 {
		t.Fatalf("denied redirect lost its original response: %q, %+v", bytes, terminal)
	}
}

func hasRedirectWitness(headers []responseHeader) bool {
	for _, row := range headers {
		if row.Key == "x-witness" && string(row.Value) == "redirect_cookie=early" {
			return true
		}
	}
	return false
}

func TestRedirectHintDeclinesAmbiguousTargetsAndNonRedirectStatus(t *testing.T) {
	locations := []string{"//127.0.0.1:1/elsewhere", "/\\spoof", "/one/../two", "/a/%2E%2e/b", "/end#fragment", "relative", "/bad%G0", "/ü", "https://other.test/"}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw := r.URL.Query().Get("loc")
		rows := []string{raw}
		if raw == "/duplicate" {
			rows = append(rows, "/second")
		}
		for _, row := range rows {
			w.Header().Add("Location", row)
		}
		code := http.StatusMovedPermanently
		if raw == "/not-redirect" {
			code = http.StatusOK
		}
		w.WriteHeader(code)
	}))
	t.Cleanup(server.Close)
	worker := binaryTestWorker(t)
	locations = append(locations, "/duplicate", "/not-redirect")
	for i, location := range locations {
		id := uint64(i*2 + 1)
		target := fmt.Sprintf("%s/?loc=%s", server.URL, url.QueryEscape(location))
		frame := fixtureGetFrame(target, id, 1500)
		frame["redirect_hint"] = true
		worker.send(frame)
		reply := worker.reply(t)
		if reply.Error != nil {
			t.Fatalf("unexpected response fault for %q: %+v", location, reply.Error)
		}
		var metadata map[string]any
		if err := json.Unmarshal(reply.Output, &metadata); err != nil {
			t.Fatal(err)
		}
		if _, found := metadata["redirect_path"]; found {
			t.Fatalf("unsafe or ambiguous target got a proposal: %q", location)
		}
		worker.send(map[string]any{"operation": "get_close", "id": id + 1, "stream_id": id})
		decodeGetReply[map[string]bool](t, worker.reply(t))
	}
}

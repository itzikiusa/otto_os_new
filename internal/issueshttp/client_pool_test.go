package issueshttp

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"otto/internal/issues"
	"sync"
	"testing"
)

func TestHTTPUsesOwnedClientPool(t *testing.T) {
	var mu sync.Mutex
	addresses := []string{}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		addresses = append(addresses, r.RemoteAddr)
		mu.Unlock()
		switch r.URL.Path {
		case "/rest/api/3/issue/K-1":
			fmt.Fprint(w, `{"key":"K-1","fields":{"summary":"fixture","status":{"name":"ok"},"issuetype":{"name":"Task"}}}`)
		case "/wiki/rest/api/content/1":
			fmt.Fprint(w, `{"id":"1","title":"fixture","body":{"storage":{"value":"<p>body</p>"}}}`)
		default:
			t.Error(r.URL.String())
			w.WriteHeader(500)
		}
	}))
	defer s.Close()
	f := setupAccounts(t)
	p := issues.NewClientPool()
	defer p.CloseIdleConnections()
	f.h.o.Clients = p
	id := accountAt(t, f, s.URL)
	for _, path := range []string{"/issue/" + id + "/K-1", "/issue/confluence/pages/1?account_id=" + id} {
		w := f.call("GET", path, "")
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	p.CloseIdleConnections()
	w := f.call("GET", "/issue/"+id+"/K-1", "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	mu.Lock()
	defer mu.Unlock()
	if len(addresses) != 3 || addresses[0] != addresses[1] || addresses[0] == addresses[2] {
		t.Fatal("handler did not use owned shared pool", addresses)
	}
}

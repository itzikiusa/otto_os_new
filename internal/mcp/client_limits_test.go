//go:build !otto_mcp_provider_disabled

package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestSourceCatalogPagingRejectsRepeatedMalformedAnd129thPage(t *testing.T) {
	for _, mode := range []string{"repeated", "malformed", "limit"} {
		t.Run(mode, func(t *testing.T) {
			var pages atomic.Int32
			peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req map[string]any
				json.NewDecoder(r.Body).Decode(&req)
				var result any
				switch req["method"] {
				case "initialize":
					result = initializeFixture()
				case "notifications/initialized":
					w.WriteHeader(202)
					return
				default:
					page := pages.Add(1)
					cursor := any(fmt.Sprint(page))
					if mode == "repeated" {
						cursor = "same"
					}
					if mode == "malformed" {
						cursor = 4
					}
					result = map[string]any{"tools": []any{map[string]any{"name": "partial"}}, "nextCursor": cursor}
				}
				json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req["id"], "result": result})
			}))
			defer peer.Close()
			client := NewClient(Transport{Kind: "http", URL: peer.URL})
			defer client.Close()
			tools, err := client.ListTools(context.Background())
			if err == nil || tools != nil {
				t.Fatal("incomplete catalog published", mode, err)
			}
			expected := int32(128)
			message := "128 page"
			if mode == "repeated" {
				expected = 2
				message = "repeated a cursor"
			}
			if mode == "malformed" {
				expected = 1
				message = "expected string"
			}
			if pages.Load() != expected || !strings.Contains(err.Error(), message) {
				t.Fatal(mode, pages.Load(), err)
			}
		})
	}
}

func TestSourceGlobal64TransportBudgetAndCanceledQueue(t *testing.T) {
	var starts atomic.Int32
	entered := make(chan struct{}, 64)
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		json.NewDecoder(r.Body).Decode(&req)
		if req["method"] == "initialize" {
			starts.Add(1)
			entered <- struct{}{}
			<-r.Context().Done()
		}
	}))
	defer peer.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var wg sync.WaitGroup
	clients := make([]*Client, 64)
	for i := range clients {
		clients[i] = NewClient(Transport{Kind: "http", URL: peer.URL})
		wg.Go(func() { _, _ = clients[i].ListTools(ctx) })
	}
	cleanup := func() {
		cancel()
		for _, client := range clients {
			client.Close()
		}
		wg.Wait()
	}
	defer cleanup()
	for range 64 {
		select {
		case <-entered:
		case <-time.After(5 * time.Second):
			t.Fatal("source transport budget did not admit 64", starts.Load())
		}
	}
	extra := NewClient(Transport{Kind: "http", URL: peer.URL})
	defer extra.Close()
	queued, stop := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer stop()
	if _, err := extra.ListTools(queued); err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatal("queued cancellation was lost", err)
	}
	if starts.Load() != 64 {
		t.Fatal("more than 64 transport actors initialized", starts.Load())
	}
	cleanup()
	// The failure/cancel paths must return all permits, not poison future work.
	select {
	case transportPermits <- struct{}{}:
		<-transportPermits
	default:
		t.Fatal("global permits leaked after joined cancellation")
	}
}

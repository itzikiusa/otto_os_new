package brokers

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"
)

func TestSourceScrapeClientIsReusedPerTLSAndProxy(t *testing.T) {
	pool := NewMetricsClients(context.Background())
	defer pool.Close()
	first := "socks5h://127.0.0.1:40001"
	client, err := pool.client(false, &first)
	if err != nil {
		t.Fatal(err)
	}
	pool.mu.Lock()
	before := len(pool.clients)
	_, present := pool.clients[metricsClientKey{proxy: first, hasProxy: true}]
	pool.mu.Unlock()
	if !present {
		t.Fatal("source cache key missing")
	}
	again, err := pool.client(false, &first)
	if err != nil || again != client {
		t.Fatal(again, err)
	}
	pool.mu.Lock()
	sameCount := len(pool.clients)
	pool.mu.Unlock()
	if sameCount > before {
		t.Fatal("same source key grew cache", sameCount, before)
	}
	second := "socks5h://127.0.0.1:40002"
	if _, err = pool.client(true, &second); err != nil {
		t.Fatal(err)
	}
	pool.mu.Lock()
	after := len(pool.clients)
	_, present = pool.clients[metricsClientKey{skipTLS: true, proxy: second, hasProxy: true}]
	pool.mu.Unlock()
	if after > 32 {
		t.Fatal("source client cache limit exceeded", after)
	}
	if !present {
		t.Fatal("distinct source TLS/proxy key missing")
	}
}

func TestMetricsClientSource32EntriesClearAllAndOwnClose(t *testing.T) {
	pool := NewMetricsClients(context.Background())
	for i := 0; i < 33; i++ {
		proxy := fmt.Sprintf("socks5h://127.0.0.1:%d", 40000+i)
		client, err := pool.client(false, &proxy)
		if err != nil || client.Timeout != 8*time.Second {
			t.Fatal(client, err)
		}
	}
	pool.mu.Lock()
	count := len(pool.clients)
	_, last := pool.clients[metricsClientKey{proxy: "socks5h://127.0.0.1:40032", hasProxy: true}]
	pool.mu.Unlock()
	if count != 1 || !last {
		t.Fatal("source clears the lot at32 rather than arbitrary LRU", count, last)
	}
	pool.Close()
	pool.Close()
	if _, err := pool.client(false, nil); err == nil {
		t.Fatal("closed client pool accepted work")
	}
}

func TestMetricsScrapeActualSOCKSNoTextCacheAndOwnedCancellation(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept-Encoding") != "" || r.Header.Get("User-Agent") != "" {
			t.Error("source request headers changed")
		}
		fmt.Fprintf(w, "process_cpu_seconds_total %d\n", hits.Add(1))
	}))
	defer server.Close()
	u, _ := url.Parse(server.URL)
	socks, _, _ := registrySOCKSFixture(t, map[string]string{"metrics.private.fixture:9644": u.Host}, false)
	pool := NewMetricsClients(context.Background())
	defer pool.Close()
	first, err := pool.Scrape(context.Background(), "http://metrics.private.fixture:9644/metrics", false, &socks)
	if err != nil || first != "process_cpu_seconds_total 1\n" {
		t.Fatal(first, err)
	}
	second, err := pool.Scrape(context.Background(), "http://metrics.private.fixture:9644/metrics", false, &socks)
	if err != nil || second != "process_cpu_seconds_total 2\n" || hits.Load() != 2 {
		t.Fatal(second, err, hits.Load())
	}
	if _, err = pool.Scrape(context.Background(), server.URL, false, nil); err == nil {
		t.Fatal("direct metrics private target was allowed")
	}
	if hits.Load() != 2 {
		t.Fatal("direct guard connected before rejecting")
	}
	stalled, requests, closed := registrySOCKSFixture(t, nil, true)
	done := make(chan error, 1)
	go func() {
		_, err := pool.Scrape(context.Background(), "http://metrics.private.fixture:9644/metrics", false, &stalled)
		done <- err
	}()
	select {
	case <-requests:
	case <-time.After(time.Second):
		t.Fatal("stalled handshake absent")
	}
	joined := make(chan struct{})
	go func() { pool.Close(); close(joined) }()
	select {
	case <-joined:
	case <-time.After(time.Second):
		t.Fatal("metrics pool did not join cancelled request")
	}
	if err = <-done; err == nil {
		t.Fatal("cancelled scrape succeeded")
	}
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("stalled metrics SOCKS socket leaked")
	}
}

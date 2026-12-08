package telemetrycollector

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestManagedCounterReadsAreActualHTTPAndMissingNeverMeansZeroSuccess(t *testing.T) {
	for _, tc := range []struct {
		body   string
		status int
		known  bool
	}{{"otelcol_exporter_sent_spans_total 4\n", 200, true}, {"# no counters\n", 200, false}, {"failure", 503, false}} {
		peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/metrics" {
				t.Error(r.URL.Path)
			}
			w.WriteHeader(tc.status)
			w.Write([]byte(tc.body))
		}))
		stats, err := readManagedExporterStats(context.Background(), peer.URL+"/metrics")
		peer.Close()
		if tc.known {
			if err != nil || stats == nil || stats.SentSpans != 4 {
				t.Fatal(stats, err)
			}
		} else if stats != nil {
			t.Fatal("invented exporter counters", stats)
		}
	}
}

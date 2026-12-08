package clickhouse

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestTransferFormatDiscoveryUsesActualServerFlags(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if string(body) == mapArraysProbeSQL {
			io.WriteString(w, "1\n")
			return
		}
		if !strings.Contains(string(body), "SELECT name, is_input, is_output FROM system.formats ORDER BY name") {
			t.Error(string(body))
			w.WriteHeader(400)
			return
		}
		io.WriteString(w, `{"meta":[{"name":"name","type":"String"},{"name":"is_input","type":"UInt8"},{"name":"is_output","type":"UInt8"}],"data":[["CSV",1,1],["ServerNewBinaryFormat",0,1],["ServerInputOnly",1,0]],"rows":3}`)
	}))
	defer server.Close()
	driver, e := New(runParser(t))
	if e != nil {
		t.Fatal(e)
	}
	cfg := httpFixtureConfig(t, server.URL)
	defer driver.Close(context.Background(), cfg.CacheKey())
	got, e := driver.DiscoverFormats(context.Background(), cfg)
	want := []FormatInfo{{Name: "CSV", Input: true, Output: true}, {Name: "ServerNewBinaryFormat", Output: true}, {Name: "ServerInputOnly", Input: true}}
	if e != nil || !reflect.DeepEqual(got, want) {
		t.Fatal(got, e)
	}
}
func TestTransferFormatDiscoveryNeverInventsFallback(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if string(b) == mapArraysProbeSQL {
			io.WriteString(w, "1\n")
			return
		}
		w.WriteHeader(500)
		io.WriteString(w, "Code: 497. format catalog permission denied")
	}))
	defer server.Close()
	driver, e := New(runParser(t))
	if e != nil {
		t.Fatal(e)
	}
	cfg := httpFixtureConfig(t, server.URL)
	defer driver.Close(context.Background(), cfg.CacheKey())
	got, e := driver.DiscoverFormats(context.Background(), cfg)
	if e == nil || len(got) != 0 || !strings.Contains(e.Error(), "permission denied") {
		t.Fatal(got, e)
	}
}

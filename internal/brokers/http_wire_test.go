package brokers

import (
	"strings"
	"testing"

	"otto/internal/httpjson"
)

func TestBrokerHTTPWireUsesTypedSerdeWithoutGenericValueOrGoScannerCap(t *testing.T) {
	for _, unknown := range []string{`"\ud800"`, strings.Repeat("[", 10050) + "0" + strings.Repeat("]", 10050)} {
		var req UpsertClusterReq
		raw := []byte(`{"name":"fixture","bootstrap_servers":"x","unknown":` + unknown + `}`)
		if _, err := httpjson.ParseField(raw, WireField(&req)); err != nil || req.Name != "fixture" || req.BootstrapServers != "x" {
			t.Fatal(req, err)
		}
	}
	var req UpsertClusterReq
	if _, err := httpjson.ParseField([]byte(`{"name":"one","name":"two","bootstrap_servers":"x"}`), WireField(&req)); err == nil || err.Status != 422 || !strings.Contains(err.Message, "duplicate field `name`") {
		t.Fatal(err)
	}
}

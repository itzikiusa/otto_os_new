package brokers

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSourceSecurityProtocolRoundtrip(t *testing.T) {
	for _, p := range []SecurityProtocol{Plaintext, SSL, SASLPlaintext, SASLSSL} {
		v, ok := ParseSecurityProtocol(p.String())
		if !ok || v != p {
			t.Fatal(p)
		}
	}
	if SASLSSL.Librdkafka() != "SASL_SSL" || !SASLSSL.UsesSASL() || !SASLSSL.UsesTLS() {
		t.Fatal("SASL_SSL")
	}
}
func TestSourceSASLMechanismRoundtrip(t *testing.T) {
	for _, m := range []SASLMechanism{Plain, ScramSHA256, ScramSHA512} {
		v, ok := ParseSASLMechanism(m.String())
		if !ok || v != m {
			t.Fatal(m)
		}
	}
	if ScramSHA256.Librdkafka() != "SCRAM-SHA-256" {
		t.Fatal("SCRAM")
	}
}
func TestSourceSASLMechanismSerdeMatchesDBStrings(t *testing.T) {
	for _, m := range []SASLMechanism{Plain, ScramSHA256, ScramSHA512} {
		b, e := json.Marshal(m)
		if e != nil || string(b) != `"`+m.String()+`"` {
			t.Fatal(string(b), e)
		}
		var back SASLMechanism
		if e = json.Unmarshal(b, &back); e != nil || back != m {
			t.Fatal(back, e)
		}
	}
	var m SASLMechanism
	if e := json.Unmarshal([]byte(`"scram_sha_512"`), &m); e != nil || m != ScramSHA512 {
		t.Fatal(m, e)
	}
}
func TestSourceUpsertSSHThreeState(t *testing.T) {
	for _, v := range []struct {
		suffix string
		state  int
	}{{"", 0}, {`,"ssh":null`, 1}, {`,"ssh":{"host":"bastion","user":"ec2-user"}`, 2}} {
		var r UpsertClusterReq
		if e := json.Unmarshal([]byte(`{"name":"c","bootstrap_servers":"b:9092"`+v.suffix+`}`), &r); e != nil {
			t.Fatal(e)
		}
		switch v.state {
		case 0:
			if r.SSH != nil {
				t.Fatal(r.SSH)
			}
		case 1:
			if r.SSH == nil || *r.SSH != nil {
				t.Fatal(r.SSH)
			}
		case 2:
			if r.SSH == nil || *r.SSH == nil || (**r.SSH).Host != "bastion" || (**r.SSH).Port != 22 || (**r.SSH).User != "ec2-user" {
				t.Fatal(r.SSH)
			}
		}
	}
}
func TestSourceConsumeReqDefaults(t *testing.T) {
	var r ConsumeReq
	if e := json.Unmarshal([]byte(`{}`), &r); e != nil || r.Limit != 50 || r.Decode != Auto || r.Start.Type != "latest" || r.Partition != nil {
		t.Fatal(r, e)
	}
}
func TestSourceStartPositionTagged(t *testing.T) {
	for _, s := range []string{`{"type":"offset","offset":42}`, `{"type":"beginning"}`} {
		var v StartPosition
		if e := json.Unmarshal([]byte(s), &v); e != nil {
			t.Fatal(e)
		}
		if strings.Contains(s, "offset") && (v.Type != "offset" || v.Offset != 42) {
			t.Fatal(v)
		}
		if strings.Contains(s, "beginning") && v.Type != "beginning" {
			t.Fatal(v)
		}
	}
}
func TestSourceExplicitResetOffsetDocumentedObject(t *testing.T) {
	var r GroupResetReq
	if e := json.Unmarshal([]byte(`{"mode":"offset","offset":42,"confirm":true}`), &r); e != nil {
		t.Fatal(e)
	}
	b, e := json.Marshal(r.Mode)
	if e != nil || string(b) != `{"mode":"offset","offset":42}` {
		t.Fatal(string(b), e)
	}
}
func TestStrictBrokerWire(t *testing.T) {
	for _, raw := range []string{`{"name":"c","name":"d","bootstrap_servers":"b"}`, `{"name":"c","bootstrap_servers":"b","tls_skip_verify":0}`, `{"name":"c","bootstrap_servers":"b","security_protocol":"SSL"}`, `{"name":"c","bootstrap_servers":"b","ssh":{"host":"h","user":"u","port":65536}}`, `{"name":"c","bootstrap_servers":"b","ssh":{"host":"h","user":"u","port":null}}`} {
		var v UpsertClusterReq
		if e := json.Unmarshal([]byte(raw), &v); e == nil {
			t.Fatal(raw)
		}
	}
	for _, raw := range []string{`{"limit":1.0}`, `{"limit":-1}`, `{"partition":2147483648}`, `{"start":{"type":"offset"}}`, `{"decode":"JSON"}`} {
		var r ConsumeReq
		if e := json.Unmarshal([]byte(raw), &r); e == nil {
			t.Fatal(raw)
		}
	}
	var p ProduceReq
	if e := json.Unmarshal([]byte(`[null,"v",[],false,false,false]`), &p); e == nil {
		t.Fatal("wrong positional value")
	}
	if e := json.Unmarshal([]byte(`[null,null,"v",[],false,false,false]`), &p); e != nil || p.Value != "v" {
		t.Fatal(p, e)
	}
}

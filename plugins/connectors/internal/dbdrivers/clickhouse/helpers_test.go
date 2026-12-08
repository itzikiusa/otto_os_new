package clickhouse

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbconfig"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"github.com/itzikiusa/otto-plugin-connectors/internal/sqlast"
	"testing"
)

func fixtureConfig(port uint16) model.Config {
	return model.FromConfig(dbconfig.ResolvedConfig{Engine: model.Clickhouse, Host: "127.0.0.1", Port: port, Params: map[string]json.RawMessage{}})
}
func TestSourceTransportAndEndpointSelection(t *testing.T) {
	for _, p := range []uint16{8123, 8443, 18123, 34567} {
		if transportFor(fixtureConfig(p)) != transportHTTP || isNativePort(p) {
			t.Fatal(p)
		}
	}
	for _, p := range []uint16{9000, 9440, 19000, 19440} {
		if transportFor(fixtureConfig(p)) != transportNative || !isNativePort(p) {
			t.Fatal(p)
		}
	}
	for _, override := range []string{"native", "Native"} {
		cfg := fixtureConfig(34567)
		cfg.Params["transport"], _ = json.Marshal(override)
		if transportFor(cfg) != transportNative {
			t.Fatal(override)
		}
	}
	cfg := fixtureConfig(9000)
	cfg.Params["transport"] = json.RawMessage(`"http"`)
	if transportFor(cfg) != transportHTTP {
		t.Fatal("explicit HTTP")
	}
	cfg = fixtureConfig(34567)
	cfg.Params["__tunnel_port"] = json.RawMessage(`9440`)
	if transportFor(cfg) != transportNative {
		t.Fatal("original tunnel port")
	}
	for _, host := range []string{"::1", "[::1]"} {
		if got := hostPort(host, 8123); got != "[::1]:8123" {
			t.Fatal(got)
		}
	}
	if escape("x\\'y") != "x\\\\''y" || escapeIdentifier("x\\`y") != "x\\\\``y" {
		t.Fatal("source escaping")
	}
}

type formatRecording struct {
	sqlast.Parser
	Cases []struct {
		SQL, Want string
		Result    json.RawMessage
		Error     *sqlast.WorkerError
	}
}

func (p formatRecording) Tokenize(_ context.Context, r sqlast.TokenizeRequest) (*sqlast.Tokens, error) {
	for _, c := range p.Cases {
		if c.SQL == r.SQL {
			if c.Error != nil {
				return nil, c.Error
			}
			var result sqlast.Tokens
			if e := json.Unmarshal(c.Result, &result); e != nil {
				return nil, e
			}
			return &result, nil
		}
	}
	return nil, fmt.Errorf("unrecorded token input %q", r.SQL)
}
func TestSourceOutputFormatRewritesWithActualTokens(t *testing.T) {
	raw, e := os.ReadFile("testdata/format-tokens.json")
	if e != nil {
		t.Fatal(e)
	}
	var p formatRecording
	if e = json.Unmarshal(raw, &p); e != nil {
		t.Fatal(e)
	}
	if len(p.Cases) != 6 {
		t.Fatal("source assertion count drift")
	}
	for i, c := range p.Cases {
		input := c.SQL
		if i == 5 {
			input += ";"
		}
		got, e := outputFormatSQL(context.Background(), p, input, "JSONCompact")
		if e != nil || got != c.Want {
			t.Fatal(c.SQL, got, c.Want, e)
		}
	}
}

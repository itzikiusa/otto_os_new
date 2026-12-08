package outward

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"otto/internal/core"
	"otto/internal/mcp/valuejson"
	"otto/internal/rustdebug"
	"reflect"
	"testing"
)

// Expected results are emitted from exact pure source bodies by the separate
// review-only Rust fixture. The coordinator independently verifies/executes it.
func TestSourceRouteOracle(t *testing.T) {
	raw, err := os.ReadFile("testdata/routes-source.json")
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(raw)
	if hex.EncodeToString(digest[:]) != "c6fa1ad419532f8d74dddac9e41b38da0589ab425020f55e159830ff677bdbfc" {
		t.Fatal("source route oracle fixture hash changed")
	}
	var cases []struct {
		ID, Tool string
		Args     json.RawMessage
		Result   struct {
			OK           bool `json:"ok"`
			Method, Path string
			HasBody      bool `json:"has_body"`
			Body         json.RawMessage
			ErrorDebug   string `json:"error_debug"`
		}
	}
	if err = json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) != 629 {
		t.Fatal("source route corpus count changed", len(cases))
	}
	for _, tc := range cases {
		for _, ordered := range []bool{false, true} {
			label := tc.ID
			if ordered {
				label += "/ordered"
			}
			t.Run(label, func(t *testing.T) {
				decode := valuejson.Decode
				if ordered {
					decode = valuejson.DecodeOrdered
				}
				args, err := decode(tc.Args)
				if err != nil {
					t.Fatal(err)
				}
				got, err := RouteFor(tc.Tool, args)
				if !tc.Result.OK {
					if err == nil {
						t.Fatal("source rejects arguments")
					}
					var problem core.Error
					if !errors.As(err, &problem) {
						t.Fatal("untyped route error", err)
					}
					names := map[core.Kind]string{core.Invalid: "Invalid", core.NotFound: "NotFound", core.Forbidden: "Forbidden", core.Conflict: "Conflict", core.Internal: "Internal", core.Upstream: "Upstream"}
					debug := names[problem.Kind] + "(" + rustdebug.Quote(problem.Detail) + ")"
					if debug != tc.Result.ErrorDebug {
						t.Fatalf("error got %s want %s", debug, tc.Result.ErrorDebug)
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				if got.Method != tc.Result.Method || got.Path != tc.Result.Path || got.HasBody != tc.Result.HasBody {
					t.Fatalf("route got %#v want %s %s body=%v", got, tc.Result.Method, tc.Result.Path, tc.Result.HasBody)
				}
				want, err := valuejson.Decode(tc.Result.Body)
				if err != nil {
					t.Fatal(err)
				}
				actual, err := valuejson.Marshal(got.Body)
				if err != nil {
					t.Fatal(err)
				}
				actualValue, err := valuejson.Decode(actual)
				if err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(actualValue, want) {
					t.Fatalf("body got %s want %s", actual, tc.Result.Body)
				}
			})
		}
	}
}

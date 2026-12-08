package clickhouse

import (
	"context"
	"encoding/json"
	"github.com/ClickHouse/ch-go/proto"
	"reflect"
	"strings"
	"testing"
)

func TestNativeFileCapabilitiesIntersectActualCatalogAndOptIn(t *testing.T) {
	address, _ := nativeFixture(t, func(q proto.Query, b *proto.Buffer) {
		if strings.HasPrefix(q.Body, "SET session_timezone") {
			proto.ServerCodeEndOfStream.Encode(b)
			return
		}
		if !strings.Contains(q.Body, discoverFormatsSQL) {
			t.Error(q.Body)
		}
		names := new(proto.ColStr)
		names.AppendArr([]string{"Native", "Parquet"})
		in := proto.ColUInt8{0, 1}
		out := proto.ColUInt8{1, 1}
		fixtureNativeRows(b, proto.Input{{Name: "name", Data: names}, {Name: "is_input", Data: &in}, {Name: "is_output", Data: &out}}, 2)
		proto.ServerCodeEndOfStream.Encode(b)
	})
	cfg := httpFixtureConfig(t, address)
	cfg.Params["transport"] = json.RawMessage(`"native"`)
	for _, opted := range []bool{false, true} {
		d, e := New(nativeTransferParser{})
		if opted {
			d, e = NewWithNativeFiles(nativeTransferParser{}, NativeFileTransferOptions{SpoolDirectory: t.TempDir(), Limits: fileLimits()})
		}
		if e != nil {
			t.Fatal(e)
		}
		caps, e := d.RawCapabilities(context.Background(), cfg)
		if e != nil {
			t.Fatal(e)
		}
		if caps.Import || caps.Export != opted || caps.NativeFormats != opted || !caps.NativeBlocks {
			t.Fatal(caps, opted)
		}
		if !opted {
			if len(caps.FileFormats) != 0 {
				t.Fatal(caps)
			}
			continue
		}
		if len(caps.FileFormats) != 1 {
			t.Fatal(caps)
		}
		f := caps.FileFormats[0]
		if f.Name != "Native" || f.Input || !f.Output || f.Settings || len(f.InputEncodings) != 0 || !reflect.DeepEqual(f.OutputEncodings, []string{"identity"}) {
			t.Fatal(f)
		}
	}
}
func TestHTTPFileCapabilitiesPreserveCatalogDirectionsAndEncoders(t *testing.T) {
	got := httpFileFormats([]FormatInfo{{Name: "CSV", Input: true, Output: true}, {Name: "ServerOutputOnly", Output: true}})
	if len(got) != 2 || got[0].Name != "CSV" || !got[0].Settings || !reflect.DeepEqual(got[0].InputEncodings, []string{"identity", "gzip", "zstd"}) || got[1].Input || len(got[1].InputEncodings) != 0 || !got[1].Output {
		t.Fatal(got)
	}
	got[0].OutputEncodings[0] = "changed"
	if httpFileFormats([]FormatInfo{{Name: "CSV", Output: true}})[0].OutputEncodings[0] != "identity" {
		t.Fatal("mutable metadata alias")
	}
}

func TestNativeFileCapabilitiesNeverInventCatalogAndOwnMetadata(t *testing.T) {
	absent := nativeFileCapabilities([]FormatInfo{{Name: "Parquet", Input: true, Output: true}}, true)
	if absent.Import || absent.Export || absent.NativeFormats || len(absent.FileFormats) != 0 {
		t.Fatal(absent)
	}
	both := nativeFileCapabilities([]FormatInfo{{Name: "Native", Input: true, Output: true}}, true)
	if !both.Import || !both.Export || !both.NativeFormats || len(both.FileFormats) != 1 {
		t.Fatal(both)
	}
	both.FileFormats[0].InputEncodings[0] = "gzip"
	if both.FileFormats[0].OutputEncodings[0] != "identity" || nativeFileCapabilities([]FormatInfo{{Name: "Native", Input: true}}, true).FileFormats[0].InputEncodings[0] != "identity" {
		t.Fatal("mutable codec metadata alias")
	}
}

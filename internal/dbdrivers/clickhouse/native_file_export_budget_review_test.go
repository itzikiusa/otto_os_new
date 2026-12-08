package clickhouse

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ClickHouse/ch-go/proto"
)

// The opt-in file adapter must apply its explicit read/allocation budgets while
// decoding native server blocks, rather than only after a complete block exists.
func TestNativeFileExportAppliesAllocationBudgetBeforeArtifactPublication(t *testing.T) {
	address, _ := nativeFixture(t, func(q proto.Query, b *proto.Buffer) {
		if strings.HasPrefix(q.Body, "SET session_timezone") {
			proto.ServerCodeEndOfStream.Encode(b)
			return
		}
		v := new(proto.ColStr)
		v.Append(strings.Repeat("x", 64))
		fixtureNativeRows(b, proto.Input{{Name: "value", Data: v}}, 1)
		proto.ServerCodeEndOfStream.Encode(b)
	})
	cfg := httpFixtureConfig(t, address)
	cfg.Params["transport"] = json.RawMessage(`"native"`)
	limits := fileLimits()
	limits.MaxAllocationBytes = 32
	d, err := NewWithNativeFiles(nativeTransferParser{}, NativeFileTransferOptions{SpoolDirectory: t.TempDir(), Limits: limits})
	if err != nil {
		t.Fatal(err)
	}
	var dst bytes.Buffer
	result, err := d.RawExport(context.Background(), cfg, RawExportRequest{Statement: "SELECT transfer_fixture", Options: RawOptions{Format: "Native"}}, &dst)
	if err == nil || !strings.Contains(err.Error(), "allocation limit") || dst.Len() != 0 || result.Completion != "" {
		t.Fatalf("file allocation budget not enforced before publication: result=%+v bytes=%d err=%v", result, dst.Len(), err)
	}
	// Ordinary typed block consumers retain their pre-existing transport scope;
	// a file adapter's budgets are never installed globally on query operations.
	rows := 0
	result, err = d.NativeExportBlocks(context.Background(), cfg, NativeExportRequest{Statement: "SELECT transfer_fixture"}, func(_ context.Context, block NativeBlock) error {
		rows += block.Rows
		if block.Rows != 0 {
			got := block.Columns[0].Data.(*NativeColumn).Values.(*proto.ColStr).Row(0)
			if got != strings.Repeat("x", 64) {
				t.Fatalf("ordinary native value changed: %q", got)
			}
		}
		return nil
	})
	if err != nil || rows != 1 || result.Completion != "native-end-of-stream" {
		t.Fatalf("file budget leaked into ordinary typed block export: rows=%d result=%+v err=%v", rows, result, err)
	}
}

func TestNativeFileExportAppliesRecursiveElementBudget(t *testing.T) {
	address, _ := nativeFixture(t, func(q proto.Query, b *proto.Buffer) {
		if strings.HasPrefix(q.Body, "SET session_timezone") {
			proto.ServerCodeEndOfStream.Encode(b)
			return
		}
		var data proto.Buffer
		data.PutUInt64(3)
		data.PutInt64(11)
		data.PutInt64(12)
		data.PutInt64(13)
		fixtureNativeRows(b, proto.Input{{Name: "value", Data: rawNativeInput{ty: "Array(Int64)", rows: 1, data: data.Buf}}}, 1)
		proto.ServerCodeEndOfStream.Encode(b)
	})
	cfg := httpFixtureConfig(t, address)
	cfg.Params["transport"] = json.RawMessage(`"native"`)
	limits := fileLimits()
	limits.MaxElements = 2
	d, err := NewWithNativeFiles(nativeTransferParser{}, NativeFileTransferOptions{SpoolDirectory: t.TempDir(), Limits: limits})
	if err != nil {
		t.Fatal(err)
	}
	var dst bytes.Buffer
	result, err := d.RawExport(context.Background(), cfg, RawExportRequest{Statement: "SELECT transfer_fixture", Options: RawOptions{Format: "Native"}}, &dst)
	if err == nil || !strings.Contains(err.Error(), "element/allocation limit") || dst.Len() != 0 || result.Completion != "" {
		t.Fatalf("recursive file element budget bypassed: result=%+v bytes=%d err=%v", result, dst.Len(), err)
	}
}

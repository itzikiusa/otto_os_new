//go:build !otto_mcp_provider_disabled

package mcp

import (
	"bufio"
	"fmt"
	"otto/internal/mcp/valuejson"
	"strings"
	"testing"
)

func TestClientRawResultRetainsOrderedAnnotationsAndPayload(t *testing.T) {
	raw := `{"id":1,"result":{"z_payload":{"z_secret":"synthetic","a_last":1},"a_annotations":{"readOnlyHint":true,"openWorldHint":false}}}`
	result, err := readUntilID(bufio.NewReader(strings.NewReader(raw+"\n")), nil, 1)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := valuejson.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"z_payload":{"z_secret":"synthetic","a_last":1},"a_annotations":{"readOnlyHint":true,"openWorldHint":false}}`
	if string(encoded) != want {
		t.Fatal("raw MCP result Value order lost")
	}
	labels := LabelTool("synthetic_read", "", clientObject(result)["a_annotations"])
	if labels.RiskLabel != "read" || labels.Mutating {
		t.Fatal("ordered annotation bypassed read hint")
	}
}
func TestOrderedResultRowsStillCapRecursively(t *testing.T) {
	value, err := valuejson.DecodeOrdered([]byte(`{"z_rows":[` + strings.Repeat(`"synthetic",`, 500) + `"last"],"a_last":true}`))
	if err != nil {
		t.Fatal(err)
	}
	shaped, rows := CapRows(value)
	raw, err := valuejson.Marshal(shaped)
	if err != nil {
		t.Fatal(err)
	}
	if rows != 501 || !strings.HasPrefix(string(raw), `{"z_rows":[`) || !strings.Contains(string(raw), fmt.Sprintf("%d items", 501)) {
		t.Fatal("ordered result bypassed row cap or order")
	}
}

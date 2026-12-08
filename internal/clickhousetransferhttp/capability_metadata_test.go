package clickhousetransferhttp

import (
	"encoding/json"
	"otto/internal/dbdrivers/clickhouse"
	"strings"
	"testing"
)

func TestFileCapabilityDTOIsExplicitAndOwnsEncodingSlices(t *testing.T) {
	source := clickhouse.RawCapabilities{Transport: "native", Import: true, Export: true, NativeBlocks: true, NativeFormats: true, FileFormats: []clickhouse.FileFormatCapability{{Name: "Native", Input: true, Output: true, InputEncodings: []string{"identity"}, OutputEncodings: []string{"identity"}}}}
	dto := capabilitiesDTO(source)
	source.FileFormats[0].InputEncodings[0] = "gzip"
	raw, e := json.Marshal(dto)
	if e != nil {
		t.Fatal(e)
	}
	for _, want := range []string{`"file_formats":[{"name":"Native","input":true,"output":true,"input_encodings":["identity"],"output_encodings":["identity"],"settings":false}]`, `"native_blocks":true`, `"reasons":[]`} {
		if !strings.Contains(string(raw), want) {
			t.Fatal(string(raw), want)
		}
	}
	empty, _ := json.Marshal(capabilitiesDTO(clickhouse.RawCapabilities{}))
	if !strings.Contains(string(empty), `"file_formats":[]`) {
		t.Fatal(string(empty))
	}
}

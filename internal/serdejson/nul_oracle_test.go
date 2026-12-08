package serdejson

import (
	"fmt"
	"testing"
)

// Exact source oracle15cases retained reports/local/serde-nul-source-v2.jsonl,
// SHA2562320a1fdb8487d0b3e43766c3a9869d5bf1d97c03644687689d2b8c8ad771a3c.
func TestTrailingNULMatchesPinnedSourceEndConsumption(t *testing.T) {
	tests := []struct {
		name, body string
		column     int
		parse      func([]byte) error
	}{
		{"typed", `{"revision":1}`, 15, func(raw []byte) error {
			_, err := Parse(raw, Schema{Name: "Revision", Fields: []Field{{Name: "revision", Kind: Int64, Required: true}}})
			if err != nil {
				return err
			}
			return nil
		}},
		{"value", `{"value":1}`, 12, func(raw []byte) error { _, err := ParseValue(raw); return err }},
		{"map", `{"a":"b"}`, 10, func(raw []byte) error { _, err := ParseStringMap(raw); return err }},
		{"empty-map", `{}`, 3, func(raw []byte) error { _, err := ParseStringMap(raw); return err }},
		{"enum", `"connection"`, 13, func(raw []byte) error {
			_, err := ParseEnum(raw, []string{"connection", "mcp_server", "aws_account", "k8s_cluster"})
			return err
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, suffix := range []string{"\x00", "\x00garbage"} {
				err := tt.parse([]byte(tt.body + suffix))
				want := fmt.Sprintf("trailing characters at line 1 column %d", tt.column)
				if err == nil || err.Error() != want {
					t.Fatalf("suffix %q got %v want %s", suffix, err, want)
				}
			}
			if err := tt.parse([]byte(tt.body + " \t\r\n")); err != nil {
				t.Fatal("valid whitespace rejected", err)
			}
		})
	}
}

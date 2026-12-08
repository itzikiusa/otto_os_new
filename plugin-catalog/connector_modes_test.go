package main

import (
	"encoding/json"
	"runtime"
	"strings"
	"testing"
)

func TestVerifyConnectorModeManifest(t *testing.T) {
	const version = "v1.2.3"
	binary := "otto-plugin-connectors-" + runtime.GOOS + "-" + runtime.GOARCH
	descriptor := descriptorForPack("connectors", version, binary)
	descriptor.Executable.SHA256 = strings.Repeat("a", 64)
	descriptor.UI.SHA256 = strings.Repeat("b", 64)
	data, err := json.Marshal(descriptor)
	if err != nil {
		t.Fatal(err)
	}
	base := strings.TrimSuffix(string(data), "}")
	for _, test := range []struct {
		name, field, want string
	}{
		{"absent", "", ""},
		{"empty", `,"connector_modes":[]`, ""},
		{"all", `,"connector_modes":["redis","mongodb","postgres","mysql","clickhouse","ssh","sftp","kafka"]`, ""},
		{"null", `,"connector_modes":null`, "must be an array"},
		{"scalar", `,"connector_modes":"redis"`, "must be an array"},
		{"wrong item type", `,"connector_modes":[1]`, "must be an array"},
		{"unknown", `,"connector_modes":["Redis"]`, "unknown connector mode"},
		{"duplicate mode", `,"connector_modes":["redis","redis"]`, "duplicate connector mode"},
		{"duplicate field", `,"connector_modes":[],"connector_modes":["redis"]`, "duplicate connector_modes field"},
		{"oversized", `,"connector_modes":["redis","mongodb","postgres","mysql","clickhouse","ssh","sftp","kafka","redis"]`, "at most 8"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var candidate packageDescriptor
			err := json.Unmarshal([]byte(base+test.field+"}"), &candidate)
			if err == nil {
				err = verifyDescriptor(candidate, "connectors", version, binary)
			}
			if test.want == "" {
				if err != nil {
					t.Fatalf("valid descriptor rejected: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("verify descriptor: %v, want %q", err, test.want)
			}
		})
	}
}

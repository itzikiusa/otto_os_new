package shortcuts

import (
	"bytes"
	"encoding/json"
	"os"
	"otto/internal/serdejson"
	"path/filepath"
)

var configSchema = serdejson.Schema{Name: "Config", Fields: []serdejson.Field{{Name: "shortcuts", Kind: serdejson.Value, Default: true, Validate: func(raw json.RawMessage) error { _, err := serdejson.ParseStringMap(raw); return err }}}}
var legacySchema = serdejson.Schema{Name: "LegacySnipConfig", Fields: []serdejson.Field{{Name: "shortcut", Kind: serdejson.String, Nullable: true, Default: true}}}

func loadConfig(dir string) map[string]string {
	config := map[string]string{}
	if dir == "" {
		return config
	}
	if raw, err := os.ReadFile(filepath.Join(dir, "shortcuts.json")); err == nil {
		if fields, err := serdejson.Parse(raw, configSchema); err == nil {
			if value, ok := fields["shortcuts"]; ok {
				if parsed, err := serdejson.ParseStringMap(value); err == nil {
					config = parsed
				}
			}
		}
	}
	if _, present := config["snip"]; !present {
		if raw, err := os.ReadFile(filepath.Join(dir, "snip.json")); err == nil {
			if fields, err := serdejson.Parse(raw, legacySchema); err == nil {
				var legacy *string
				if raw, ok := fields["shortcut"]; ok && json.Unmarshal(raw, &legacy) == nil && legacy != nil {
					config["snip"] = *legacy
				}
			}
		}
	}
	return config
}

// Source saves configuration best-effort after successful OS registration. A
// failed write must not claim that an accepted global chord was unregistered.
func saveConfig(dir string, config map[string]string) {
	if dir == "" {
		return
	}
	if os.MkdirAll(dir, 0700) != nil {
		return
	}
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if encoder.Encode(struct {
		Shortcuts map[string]string `json:"shortcuts"`
	}{config}) != nil {
		return
	}
	raw := bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
	path := filepath.Join(dir, "shortcuts.json")
	temporary := path + ".tmp"
	if os.WriteFile(temporary, raw, 0600) == nil {
		_ = os.Rename(temporary, path)
	}
}

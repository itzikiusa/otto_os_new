package improve

import (
	"context"
	"strings"
	"testing"
)

// The source daemon unifies serde_json preserve_order through otto-design.
// config::write_config clones that object and replaces its existing slot;
// ImprovementsRepo's caller commits Value::to_string without a sorted-map hop.
func TestReviewImproveConfigSaveRetainsOtherSettingsPositions(t *testing.T) {
	t.Parallel()
	e, f := manualEngine(t)
	const original = `{"z_user_setting":{"z":1,"a":2},"self_improvement":{},"a_user_setting":3}`
	if _, err := f.s.Writer.Exec(`UPDATE workspaces SET settings_json=? WHERE id=?`, original, f.ws); err != nil {
		t.Fatal(err)
	}
	_, err := e.UpdateConfig(context.Background(), f.ws, UpdateConfigRequest{CadenceMinutes: 60, LookbackHours: 24, Autonomy: Tiered, Providers: []string{"claude"}})
	if err != nil {
		t.Fatal(err)
	}
	var saved string
	if err := f.s.Reader.QueryRow(`SELECT settings_json FROM workspaces WHERE id=?`, f.ws).Scan(&saved); err != nil {
		t.Fatal(err)
	}
	z, config, a := strings.Index(saved, `"z_user_setting"`), strings.Index(saved, `"self_improvement"`), strings.Index(saved, `"a_user_setting"`)
	if z < 0 || config <= z || a <= config || !strings.Contains(saved, `"z_user_setting":{"z":1,"a":2}`) {
		t.Fatalf("config save reordered unrelated source settings: %s", saved)
	}
}

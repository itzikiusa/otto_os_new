package adoptionqualify

import (
	"bytes"
	"context"
	"database/sql"
	"testing"
)

func TestCanonicalMetadataWireEscapesDELAsUpstreamPython(t *testing.T) {
	raw, err := pythonJSON(map[string]any{"text": "ASCII <>&\x7f café 😀"})
	if err != nil {
		t.Fatal(err)
	}
	want := []byte(`{"text":"ASCII <>&\u007f caf\u00e9 \ud83d\ude00"}`)
	if !bytes.Equal(raw, want) {
		t.Fatal("metadata schema hashing diverges from upstream ensure_ascii wire")
	}
}
func TestAuthorityIgnoresUnreachableDerivedVaultIndexRows(t *testing.T) {
	// Derived indexes intentionally have no parent FK; old consumers query by a
	// real selected vault, so unreachable orphan cache rows are harmless.
	f := rebindFixtureAfterMutation(t, fixture(t), func(db *sql.DB) {
		if _, err := db.Exec(`INSERT INTO vault_notes(vault_id,path)VALUES(999,'orphan.md');INSERT INTO vault_files(vault_id,path)VALUES(999,'orphan.png')`); err != nil {
			t.Fatal(err)
		}
	})
	snapshot := verify(t, f)
	raw, err := snapshot.Authority(context.Background(), NativeSelection{Windows: []string{"main"}, SourceAPIOrigin: "http://127.0.0.1:7700", TargetAPIOrigin: "http://127.0.0.1:17700"})
	if err != nil {
		t.Fatal("harmless unreachable index rows blocked copying real vault state")
	}
	authority := object(t, raw)
	paths := authority["vault_paths"].(map[string]any)
	if len(paths) != 1 || len(paths["1"].([]any)) != 2 {
		t.Fatal("derived orphan rows became copied vault identities")
	}
	assertTree(t, f)
}

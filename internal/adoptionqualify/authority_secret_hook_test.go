package adoptionqualify

import (
	"context"
	"testing"
)

func TestAuthorityUsesSharedSourceSecretReferenceInventory(t *testing.T) {
	f := fixture(t)
	snapshot := verify(t, f)
	raw, err := snapshot.Authority(context.Background(), NativeSelection{Windows: []string{"main"}, SourceAPIOrigin: "http://127.0.0.1:7700", TargetAPIOrigin: "http://127.0.0.1:17700"})
	if err != nil {
		t.Fatal(err)
	}
	result := object(t, raw)
	refs := result["ids"].(map[string]any)["secret_refs"].([]any)
	if len(refs) != 1 || refs[0] != "opaque-fixture-ref" {
		t.Fatal("authority omitted actual copied secret references or fabricated draft refs")
	}
	assertTree(t, f)
}

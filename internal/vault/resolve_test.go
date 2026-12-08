package vault

import "testing"

func TestSourceResolution(t *testing.T) {
	ix := NewResolveIndex([]string{"index.md", "services/auth-api.md", "services/orders-api.md", "tables/Customers.md", "notes/deep/Unique Note.md", "a/dup.md", "b/dup.md", "assets/img.png", "releases/Release 1.2.md", "assets/v1.2.png"})
	for _, tc := range []struct{ src, raw, want string }{
		{"services/auth-api.md", "/tables/customers.md", "tables/Customers.md"},
		{"services/auth-api.md", "orders-api.md", "services/orders-api.md"},
		{"services/auth-api.md", "../tables/Customers.md", "tables/Customers.md"},
		{"services/auth-api.md", "../../escape.md", ""},
		{"index.md", "services/auth-api", "services/auth-api.md"},
		{"index.md", "unique note", "notes/deep/Unique Note.md"},
		{"index.md", "customers", "tables/Customers.md"}, {"index.md", "dup", ""},
		{"index.md", "Release 1.2", "releases/Release 1.2.md"}, {"index.md", "releases/Release 1.2", "releases/Release 1.2.md"},
		{"index.md", "v1.2.png", "assets/v1.2.png"}, {"index.md", "img.png", "assets/img.png"},
	} {
		got := ix.Resolve(tc.src, tc.raw)
		if (got == nil && tc.want != "") || (got != nil && *got != tc.want) {
			t.Fatal(tc, got)
		}
	}
}
func TestSourceResolveMutationsAndUnicode(t *testing.T) {
	ix := NewResolveIndex([]string{"a/dup.md", "b/dup.md"})
	ix.Remove("b/dup.md")
	if got := ix.Resolve("index.md", "dup"); got == nil || *got != "a/dup.md" {
		t.Fatal(got)
	}
	ix.Insert("a/dup.md")
	if got := ix.Resolve("index.md", "dup"); got == nil {
		t.Fatal("reinsert duplicated basename")
	}
	ix = NewResolveIndex([]string{"Note.md", "note.md"})
	if got := ix.Resolve("index.md", "/Note.md"); got == nil || *got != "note.md" {
		t.Fatal(got)
	}
	ix.Remove("note.md")
	if got := ix.Resolve("index.md", "/Note.md"); got == nil || *got != "Note.md" {
		t.Fatal(got)
	}
	ix = NewResolveIndex([]string{"ΟΣ/Doc.md"})
	if got := ix.Resolve("index.md", "/ος/doc.md"); got == nil || *got != "ΟΣ/Doc.md" {
		t.Fatal("contextual lowercase", got)
	}
	for _, tc := range []struct {
		dir, rel, want string
		ok             bool
	}{{"a/b", "../c", "a/c", true}, {"", "../escape", "", false}, {"a", "../../escape", "", false}, {"a", "./b//c", "a/b/c", true}, {"a//b", "../c", "a//c", true}} {
		got := JoinNormalize(tc.dir, tc.rel)
		if (got != nil) != tc.ok || got != nil && *got != tc.want {
			t.Fatal(tc, got)
		}
	}
}

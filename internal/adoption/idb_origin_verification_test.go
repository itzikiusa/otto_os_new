package adoption

import (
	"context"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func emptyActualOriginFixture(t *testing.T) (string, string, string) {
	t.Helper()
	root, e := filepath.EvalSymlinks(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	origins := filepath.Join(root, "Origins")
	name := "vjG03v4fujYOJSJfdEsvRbk-Qey5-v4keXDRkZa_DpE"
	client := filepath.Join(origins, name, name)
	if e = os.MkdirAll(client, 0700); e != nil {
		t.Fatal(e)
	}
	// Independently retained INSTALLED WebKit producer bytes, not this decoder's
	// self-generated encoding: native-idb-go-per-store-capture-qualified-20261027.
	salt, e := hex.DecodeString("bc0904a456dc51d6")
	if e != nil {
		t.Fatal(e)
	}
	origin, e := hex.DecodeString("0500000001746175726909000000016c6f63616c686f7374000500000001746175726909000000016c6f63616c686f737400")
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(origins, "salt"), salt, 0600); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(client, "origin"), origin, 0600); e != nil {
		t.Fatal(e)
	}
	return origins, name, client
}
func TestVerifyIndexedDBOriginWithoutDatabaseUsesActualProducerVector(t *testing.T) {
	origins, name, client := emptyActualOriginFixture(t)
	before, e := os.ReadFile(filepath.Join(client, "origin"))
	if e != nil {
		t.Fatal(e)
	}
	binding, e := VerifyIndexedDBOrigin(context.Background(), origins, name, name, "little")
	if e != nil {
		t.Fatal(e)
	}
	if binding.SourceOrigin != "tauri://localhost" || !binding.OriginBindingVerified || binding.SaltSHA256 != "778e5589149bd221133c832914544edc91fcc9849141b5e150f4e4d101615a92" || binding.OriginMetadataSHA256 != "6cfb2ed92f8d214273755c6245f76e9123ff919440ce8fc474293522ecd7772d" {
		t.Fatal("actual installed metadata/hash vector not verified")
	}
	after, e := os.ReadFile(filepath.Join(client, "origin"))
	if e != nil || string(before) != string(after) {
		t.Fatal("verification modified source")
	}
	if _, e = os.Lstat(filepath.Join(client, "IndexedDB")); !os.IsNotExist(e) {
		t.Fatal("readonly origin verification created database metadata", e)
	}
}
func TestVerifyIndexedDBOriginRejectsForeignMetadataAndLifetime(t *testing.T) {
	for _, kind := range []string{"hash", "tuple", "endian", "symlink", "cancel", "nil"} {
		t.Run(kind, func(t *testing.T) {
			origins, name, client := emptyActualOriginFixture(t)
			top, order := name, "little"
			ctx := context.Background()
			switch kind {
			case "hash":
				top = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
			case "tuple":
				path := filepath.Join(client, "origin")
				raw, e := os.ReadFile(path)
				if e != nil {
					t.Fatal(e)
				}
				raw = append(raw, 0)
				if e = os.WriteFile(path, raw, 0600); e != nil {
					t.Fatal(e)
				}
			case "endian":
				order = "big"
			case "symlink":
				path := filepath.Join(client, "origin")
				target := filepath.Join(client, "saved-origin")
				if e := os.Rename(path, target); e != nil {
					t.Fatal(e)
				}
				if e := os.Symlink(target, path); e != nil {
					t.Fatal(e)
				}
			case "cancel":
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
			case "nil":
				ctx = nil
			}
			if _, e := VerifyIndexedDBOrigin(ctx, origins, top, name, order); e == nil {
				t.Fatal("unqualified source selection accepted", kind)
			}
		})
	}
}

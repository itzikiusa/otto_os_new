package main

import (
	"context"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func nativeInventoryFixture(t *testing.T) nativeExportCaptureOptions {
	t.Helper()
	root, e := filepath.EvalSymlinks(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	name := "vjG03v4fujYOJSJfdEsvRbk-Qey5-v4keXDRkZa_DpE"
	origins := filepath.Join(root, "Origins")
	client := filepath.Join(origins, name, name)
	if e = os.MkdirAll(client, 0700); e != nil {
		t.Fatal(e)
	}
	salt, e := hex.DecodeString("bc0904a456dc51d6")
	if e != nil {
		t.Fatal(e)
	}
	origin, e := hex.DecodeString("0500000001746175726909000000016c6f63616c686f7374000500000001746175726909000000016c6f63616c686f737400")
	if e != nil {
		t.Fatal(e)
	}
	for path, raw := range map[string][]byte{filepath.Join(origins, "salt"): salt, filepath.Join(client, "origin"): origin} {
		if e = os.WriteFile(path, raw, 0600); e != nil {
			t.Fatal(e)
		}
	}
	return nativeExportCaptureOptions{Origins: origins, TopDirectory: name, ClientDirectory: name}
}
func nativeInventoryDatabase(t *testing.T, options nativeExportCaptureOptions, relative string) {
	t.Helper()
	directory := filepath.Join(options.Origins, options.TopDirectory, options.ClientDirectory, "IndexedDB", relative)
	if e := os.MkdirAll(directory, 0700); e != nil {
		t.Fatal(e)
	}
	// Inventory NEVER opens SQLite. These deliberately non-SQLite bytes cannot
	// establish capture/native validity; they test only omission/path accounting.
	if e := os.WriteFile(filepath.Join(directory, "IndexedDB.sqlite3"), []byte("inventory-only"), 0600); e != nil {
		t.Fatal(e)
	}
}
func TestNativeExportInventoryActualEmptyOriginDoesNotInventStores(t *testing.T) {
	options := nativeInventoryFixture(t)
	binding, e := nativeExportVerifyInventory(context.Background(), options)
	if e != nil || !binding.OriginBindingVerified {
		t.Fatal("empty but real source origin not verified", e)
	}
	if _, e = os.Stat(filepath.Join(options.Origins, options.TopDirectory, options.ClientDirectory, "IndexedDB")); !os.IsNotExist(e) {
		t.Fatal("readonly inventory created state", e)
	}
}
func TestNativeExportInventoryRequiresExactCompleteSourceDatabaseSet(t *testing.T) {
	options := nativeInventoryFixture(t)
	nativeInventoryDatabase(t, options, "editor-db")
	nativeInventoryDatabase(t, options, "clip-db")
	options.Stores = []nativeExportStoreSelection{{Store: "otto-editor-history", DatabaseRelative: "editor-db"}, {Store: "otto-clip-history", DatabaseRelative: "clip-db"}}
	if _, e := nativeExportVerifyInventory(context.Background(), options); e != nil {
		t.Fatal(e)
	}
	options.Stores = options.Stores[:1]
	if _, e := nativeExportVerifyInventory(context.Background(), options); e == nil {
		t.Fatal("omitted clipboard history was silently accepted as absent")
	}
	options.Stores = nil
	if _, e := nativeExportVerifyInventory(context.Background(), options); e == nil {
		t.Fatal("existing source histories silently reported empty")
	}
}
func TestNativeExportInventoryRefusesMissingTraversalAndUnexpectedPayload(t *testing.T) {
	for _, kind := range []string{"missing", "traversal", "symlink", "payload", "foreign-hash"} {
		t.Run(kind, func(t *testing.T) {
			options := nativeInventoryFixture(t)
			switch kind {
			case "missing":
				options.Stores = []nativeExportStoreSelection{{Store: "otto-editor-history", DatabaseRelative: "missing-db"}}
			case "traversal":
				options.Stores = []nativeExportStoreSelection{{Store: "otto-editor-history", DatabaseRelative: "../outside"}}
			case "symlink":
				directory := filepath.Join(options.Origins, options.TopDirectory, options.ClientDirectory, "IndexedDB")
				if e := os.Symlink(t.TempDir(), directory); e != nil {
					t.Fatal(e)
				}
			case "payload":
				directory := filepath.Join(options.Origins, options.TopDirectory, options.ClientDirectory, "IndexedDB")
				if e := os.Mkdir(directory, 0700); e != nil {
					t.Fatal(e)
				}
				if e := os.WriteFile(filepath.Join(directory, "unknown-payload"), []byte("keep"), 0600); e != nil {
					t.Fatal(e)
				}
			case "foreign-hash":
				options.TopDirectory = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
			}
			if _, e := nativeExportVerifyInventory(context.Background(), options); e == nil {
				t.Fatal("incomplete/unsafe inventory accepted", kind)
			}
		})
	}
}

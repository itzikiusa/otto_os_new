package clickhouse

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestNativeCLISelectedArtifactPreservesExplicitSymlinkChoiceAndQualification(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "finished-client")
	if e := os.WriteFile(target, []byte("synthetic never-executed artifact"), 0700); e != nil {
		t.Fatal(e)
	}
	link := filepath.Join(dir, "selected-client")
	if e := os.Symlink(target, link); e != nil {
		t.Fatal(e)
	}
	calls := 0
	options, e := nativeCLIOptionsForSelection(context.Background(), link, dir, 4096, func(ctx context.Context, path, sha string) error {
		calls++
		if path != target || sha != nativeCLICatalogArtifactSHA {
			t.Fatal(path, sha)
		}
		return nil
	})
	if e != nil || calls != 1 || options.Binary != target || options.MaxArtifactBytes != 4096 || options.MaxDecodedBytes != 4096 || !options.TLSQualified || !options.ManagedReadonlyQualified || len(options.QualifiedFormats) != 2 {
		t.Fatal(options, e, calls)
	}
	for _, format := range options.QualifiedFormats {
		if !format.Input || !format.Output {
			t.Fatal("proved managed transfer direction missing", format)
		}
	}
	if options.QualifiedFormats[0].Name != "CSVWithNames" || options.QualifiedFormats[1].Name != "JSONEachRow" {
		t.Fatal(options.QualifiedFormats)
	}
}
func TestNativeCLISelectedArtifactCannotFabricateQualificationOnVerifierFailure(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "finished-client")
	if e := os.WriteFile(target, []byte("synthetic"), 0700); e != nil {
		t.Fatal(e)
	}
	sentinel := errors.New("unqualified selected artifact")
	options, e := nativeCLIOptionsForSelection(context.Background(), target, dir, 10, func(context.Context, string, string) error { return sentinel })
	if !errors.Is(e, sentinel) || options.Binary != "" || len(options.QualifiedFormats) != 0 {
		t.Fatal(options, e)
	}
	if _, e := NativeCLIOptionsForSelectedArtifact(context.Background(), target, dir, 10); e == nil {
		t.Fatal("unknown actual artifact inherited catalog qualification")
	}
}

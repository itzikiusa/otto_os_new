package daemon

import (
	"context"
	"errors"
	"os"
	"otto/internal/dbdrivers/clickhouse"
	"otto/internal/state"
	"path/filepath"
	"testing"
)

type nativeCLISelectionFixture struct {
	binary string
	err    error
	calls  int
}

func (s *nativeCLISelectionFixture) SelectedClickHouseArtifact(context.Context) (string, error) {
	s.calls++
	return s.binary, s.err
}
func TestDatabaseNativeCLIUsesCapturedSelectionAndPrivateSpoolWithoutNewDiscovery(t *testing.T) {
	ctx := context.Background()
	store, e := state.Open(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		if e := store.Close(); e != nil {
			t.Error(e)
		}
	})
	selected := &nativeCLISelectionFixture{binary: "/captured/source-loader/clickhouse"}
	calls := 0
	options, e := databaseNativeCLISelection(ctx, store, selected, BootOptions{TransferSpoolBytes: 4096}, func(ctx context.Context, binary, spool string, maximum int64) (clickhouse.NativeCLITransferOptions, error) {
		calls++
		if binary != selected.binary || maximum != 4096 {
			t.Fatal(binary, maximum)
		}
		info, e := os.Lstat(spool)
		if e != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
			t.Fatal("host selection did not use owned private spool", e)
		}
		return clickhouse.NativeCLITransferOptions{Binary: binary, SpoolDirectory: spool, MaxArtifactBytes: maximum}, nil
	})
	if e != nil || options == nil || options.Binary != selected.binary || selected.calls != 1 || calls != 1 {
		t.Fatal(options, e, selected.calls, calls)
	}
}
func TestDatabaseNativeCLIExplicitHostOptionsRemainCopiedAuthority(t *testing.T) {
	supplied := &clickhouse.NativeCLITransferOptions{Binary: "/explicit/finished/helper", QualifiedFormats: []clickhouse.FormatInfo{{Name: "CSVWithNames", Input: true, Output: true}}, ManagedReadonlyQualified: true}
	selected := &nativeCLISelectionFixture{err: errors.New("must not discover another artifact")}
	options, e := databaseNativeCLISelection(context.Background(), nil, selected, BootOptions{NativeCLITransfers: supplied}, nil)
	if e != nil || options == nil || selected.calls != 0 || !options.ManagedReadonlyQualified {
		t.Fatal(options, e, selected.calls)
	}
	options.QualifiedFormats[0].Name = "changed"
	if supplied.QualifiedFormats[0].Name != "CSVWithNames" {
		t.Fatal("host snapshot aliases caller's qualification")
	}
}
func TestDatabaseNativeCLIAbsentOrUnqualifiedSelectionDoesNotInventCapability(t *testing.T) {
	for _, selected := range []nativeCLISelection{nil, &nativeCLISelectionFixture{}, &nativeCLISelectionFixture{err: errors.New("source loader unavailable")}} {
		options, e := databaseNativeCLISelection(context.Background(), nil, selected, BootOptions{}, nil)
		if e != nil || options != nil {
			t.Fatal(options, e)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e := databaseNativeCLISelection(ctx, nil, nil, BootOptions{}, nil); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}

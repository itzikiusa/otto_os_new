package clickhousetransfer

import (
	"context"
	"testing"
)

// Exercise the actual transfer fixture rather than another wrapper around the
// pool. Core testfixture tests already cover templates, migrations and sealing.
func TestActualTransferFeatureFixturesKeepStateAndLifetimeIndependent(t *testing.T) {
	peer := framedPeer(t, []byte("private-fixture"), false)
	t.Cleanup(peer.Close)
	first, a, firstConnection, _, _ := actualTransferService(t, peer.URL)
	t.Cleanup(func() {
		if err := first.Close(); err != nil {
			t.Error(err)
		}
	})
	second, b, secondConnection, _, _ := actualTransferService(t, peer.URL)
	t.Cleanup(func() {
		if err := second.Close(); err != nil {
			t.Error(err)
		}
	})
	if a == b || a.Reader == b.Reader || a.Writer == b.Writer || first.store != a || second.store != b {
		t.Fatal("actual transfer fixtures share mutable state authority")
	}
	if _, err := a.Writer.Exec(`INSERT INTO settings(key,value_json) VALUES('private-transfer-fixture','"only-first"')`); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := b.Reader.QueryRow(`SELECT count(*) FROM settings WHERE key='private-transfer-fixture'`).Scan(&count); err != nil || count != 0 {
		t.Fatal("private settings leaked across transfer fixtures", count, err)
	}
	if err := b.Reader.QueryRow(`SELECT count(*) FROM connections WHERE id=?`, firstConnection).Scan(&count); err != nil || count != 0 {
		t.Fatal("foreign transfer connection leaked across fixtures", count, err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	if err := b.Reader.PingContext(context.Background()); err != nil {
		t.Fatal("closing first fixture retired second store", err)
	}
	if err := second.store.Reader.QueryRow(`SELECT count(*) FROM connections WHERE id=?`, secondConnection).Scan(&count); err != nil || count != 1 {
		t.Fatal("second service lost its own connection after first close", count, err)
	}
}

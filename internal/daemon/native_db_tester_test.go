package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"otto/internal/auth"
	"otto/internal/connectionsrepo"
	"otto/internal/dbdrivers/clickhouse"
	"otto/internal/dbdrivers/model"
	"otto/internal/dbdrivers/mongodb"
	"otto/internal/dbdrivers/mysql"
	"otto/internal/dbdrivers/postgres"
	"otto/internal/dbdrivers/redis"
	"otto/internal/dbviewer"
	"otto/internal/identity"
	"otto/internal/secrets"
	"otto/internal/sqlast"
	"otto/internal/state"
	"path/filepath"
	"testing"
)

func TestNativeDBTesterSourceProjectionAndUnboundFailure(t *testing.T) {
	latency := uint64(7)
	version := "private-version"
	for _, tc := range []struct {
		result model.TestResult
		want   string
	}{{model.TestResult{OK: true, Message: "Connected", LatencyMS: &latency, ServerVersion: &version}, "ok — private-version"}, {model.TestResult{OK: true, Message: "Connected", LatencyMS: &latency}, "Connected"}, {model.TestResult{OK: false, Message: "native failure", LatencyMS: &latency, ServerVersion: &version}, "native failure"}} {
		got := nativeDBTestResponse(tc.result)
		if got.Message != tc.want || got.OK != tc.result.OK || got.LatencyMS != tc.result.LatencyMS || got.WarnArgv || got.WarnKeyPerms != nil || got.Hint != nil {
			t.Fatal(got)
		}
	}
	bridge := newNativeDBTester()
	if _, err := bridge.Test(context.Background(), auth.Context{}, connectionsrepo.Connection{}); err == nil {
		t.Fatal("unbound native bridge succeeded")
	}
	if err := bridge.Bind(nil); err == nil {
		t.Fatal("nil shared service admitted")
	}
}

type nativeDBProbeParser struct{ sqlast.Parser }

func TestNativeDBTesterBorrowsActualFiveDriverServiceAndLiveActor(t *testing.T) {
	ctx := context.Background()
	store, err := state.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	user, err := identity.New(store).Create(ctx, "native-probe-owner", "fixture-hash", "Native probe", true)
	if err != nil {
		t.Fatal(err)
	}
	backend := secrets.NewFileStore(t.TempDir())
	parser := nativeDBProbeParser{}
	my, err := mysql.New(parser)
	if err != nil {
		t.Fatal(err)
	}
	pg, err := postgres.New(parser)
	if err != nil {
		t.Fatal(err)
	}
	ch, err := clickhouse.New(parser)
	if err != nil {
		t.Fatal(err)
	}
	rd, err := redis.New()
	if err != nil {
		t.Fatal(err)
	}
	registry, err := dbviewer.NewRegistry(my, pg, ch, rd, mongodb.New(parser))
	if err != nil {
		t.Fatal(err)
	}
	service, err := dbviewer.New(store, dbviewer.Options{Registry: registry, Secrets: backend, Parser: parser})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close(context.Background())
	peer, _, _ := databaseRedisPeer(t)
	params := json.RawMessage(fmt.Sprintf(`{"host":"127.0.0.1","port":%d}`, peer.Port()))
	c, err := connectionsrepo.New(store).Create(ctx, connectionsrepo.NewConnection{Name: "Actual private Redis", Kind: connectionsrepo.Redis, Params: params, CreatedBy: user.ID})
	if err != nil {
		t.Fatal(err)
	}
	bridge := newNativeDBTester()
	if err := bridge.Bind(service); err != nil {
		t.Fatal(err)
	}
	if !bridge.UsesDatabase(service) {
		t.Fatal("service ownership diverged")
	}
	if err := bridge.Bind(service); err == nil {
		t.Fatal("second binding admitted")
	}
	a := auth.Context{RealUser: user, EffectiveUser: user}
	out, err := bridge.Test(ctx, a, c)
	if err != nil || !out.OK || out.LatencyMS == nil || out.Message != "ok — 8.0.1" || out.WarnArgv {
		t.Fatal(out, err)
	}
	// The adapter does not trust the captured auth.User after native DB access is revoked.
	if _, err = store.Writer.ExecContext(ctx, `UPDATE users SET disabled=1 WHERE id=?`, user.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = bridge.Test(ctx, a, c); err == nil {
		t.Fatal("disabled captured actor reused")
	}
	bridge.ForgetSecret("opaque-private-reference")
	bridge.CloseConnection(ctx, c.ID)
	newNativeDBTester().CloseConnection(ctx, "unbound-id")
	if _, err = store.Reader.ExecContext(ctx, `SELECT 1`); err != nil {
		t.Fatal("adapter closed borrowed state", err)
	}
}

package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"otto/internal/connectionruntime"
	"otto/internal/connectionshttp"
	"otto/internal/connectionsrepo"
	"otto/internal/sshplan"
	"otto/internal/state"
	"otto/internal/workspaces"
	"sync/atomic"
	"testing"
)

func TestIntegratedSavedConnectionUsesActualNativeDatabase(t *testing.T) {
	var cli atomic.Int32
	f := integrated(t, func(_ *state.Store, o *BootOptions) {
		o.ProbeExecutor = connectionruntime.ExecutorFunc(func(context.Context, sshplan.CommandSpec, []byte) (connectionruntime.Output, error) {
			cli.Add(1)
			return connectionruntime.Output{}, errors.New("unexpected CLI probe")
		})
	})
	root, token := seedAccount(t, f, "native-mount-root", true)
	ws, e := workspaces.New(f.store).Create(context.Background(), "Native mount", t.TempDir(), root.ID)
	if e != nil {
		t.Fatal(e)
	}
	peer, _, _ := databaseRedisPeer(t)
	c, e := connectionsrepo.New(f.store).Create(context.Background(), connectionsrepo.NewConnection{WorkspaceID: &ws.ID, Name: "Native mounted", Kind: connectionsrepo.Redis, Params: json.RawMessage(fmt.Sprintf(`{"host":"127.0.0.1","port":%d}`, peer.Port())), CreatedBy: root.ID})
	if e != nil {
		t.Fatal(e)
	}
	path := "/api/v1/connections/" + c.ID + "/test"
	status(t, call(t, f.app.handler, "POST", path, "", "", nil), 401)
	response := call(t, f.app.handler, "POST", path, "", token, nil)
	status(t, response, 200)
	var got connectionshttp.TestResponse
	if e = json.Unmarshal(response.Body.Bytes(), &got); e != nil {
		t.Fatal(e)
	}
	if !got.OK || got.Message != "ok — 8.0.1" || got.WarnArgv || got.LatencyMS == nil || cli.Load() != 0 {
		t.Fatal(got, cli.Load())
	}
}

package daemon

import (
	"context"
	"errors"
	"otto/internal/auth"
	"otto/internal/connectionshttp"
	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"otto/internal/dbdrivers/model"
	"otto/internal/dbviewer"
	"sync/atomic"
)

// nativeDBTester borrows the application's one DB Explorer service. Features
// are assembled before that service, so boot binds it exactly once before any
// request admission. An unbound adapter fails rather than launching a CLI.
// The DB runtime retains all registry, secret-cache, tunnel and Close ownership.
type nativeDBTester struct {
	db atomic.Pointer[dbviewer.Service]
}

func newNativeDBTester() *nativeDBTester { return &nativeDBTester{} }
func (t *nativeDBTester) Bind(db *dbviewer.Service) error {
	if t == nil || db == nil {
		return errors.New("native database tester requires the actual shared database service")
	}
	if !t.db.CompareAndSwap(nil, db) {
		return errors.New("native database tester is already bound")
	}
	return nil
}
func (t *nativeDBTester) UsesDatabase(db *dbviewer.Service) bool {
	return t != nil && db != nil && t.db.Load() == db
}
func (t *nativeDBTester) Test(ctx context.Context, a auth.Context, c connectionsrepo.Connection) (connectionshttp.TestResponse, error) {
	if t == nil || t.db.Load() == nil {
		return connectionshttp.TestResponse{}, core.Error{Kind: core.Internal, Detail: "native database probe runtime is not configured"}
	}
	result, err := t.db.Load().Test(ctx, c.ID, a.EffectiveUser.ID)
	if err != nil {
		return connectionshttp.TestResponse{}, err
	}
	return nativeDBTestResponse(result), nil
}
func (t *nativeDBTester) ForgetSecret(ref string) {
	if t != nil {
		if db := t.db.Load(); db != nil {
			db.ForgetSecret(ref)
		}
	}
}
func (t *nativeDBTester) CloseConnection(ctx context.Context, id string) {
	if t != nil {
		if db := t.db.Load(); db != nil {
			_ = db.CloseConnection(ctx, id)
		}
	}
}

// Source DbViewerTester preserves the driver's failure message, including when
// a failure carries a version. A successful version replaces the success text.
func nativeDBTestResponse(result model.TestResult) connectionshttp.TestResponse {
	message := result.Message
	if result.OK && result.ServerVersion != nil {
		message = "ok — " + *result.ServerVersion
	}
	return connectionshttp.TestResponse{OK: result.OK, LatencyMS: result.LatencyMS, Message: message, WarnArgv: false}
}

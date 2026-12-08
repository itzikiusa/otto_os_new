package dbviewer

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"io"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/dbconfig"
	"otto/internal/dbdrivers/importer"
	"otto/internal/dbdrivers/model"
	"otto/internal/dbdrivers/rawtransfer"
	"strings"
	"sync"
	"time"
)

func transferDatabase(database string) (string, *string, error) {
	database = strings.TrimSpace(database)
	node := "db:" + database
	child := accessChild(&node)
	if database == "" || child == nil || *child != database {
		return "", nil, core.Error{Kind: core.Invalid, Detail: "select one canonical database before transferring data"}
	}
	return database, &node, nil
}
func transferExtension(r *resolved) (rawtransfer.Driver, error) {
	if r.config.Engine != model.Clickhouse {
		return nil, core.Error{Kind: core.Invalid, Detail: "raw and columnar transfers require ClickHouse"}
	}
	driver, ok := r.driver.(rawtransfer.Driver)
	if !ok || nilInterface(driver) {
		return nil, core.Error{Kind: core.Invalid, Detail: "ClickHouse transfer transport is unavailable"}
	}
	return driver, nil
}
func (s *Service) transferActor(ctx context.Context, snap accessSnapshot, user string, execution bool) error {
	current, e := s.access.currentUser(ctx, snap.connection, user)
	if e != nil {
		return e
	}
	need, role := access.View, auth.Viewer
	if execution && snap.policy.Mode == access.Legacy {
		need, role = access.Edit, auth.Editor
	}
	if e = s.access.grants.CheckGlobal(ctx, current, access.Database, need, "Database feature access required"); e != nil {
		return e
	}
	if snap.connection.WorkspaceID != nil {
		return s.access.roles.Check(ctx, current, *snap.connection.WorkspaceID, role)
	}
	return nil
}
func (s *Service) transferMetadata(ctx context.Context, id, user string, node *string) (*resolved, rawtransfer.Driver, error) {
	snap, e := s.accessSnapshot(ctx, id)
	if e != nil {
		return nil, nil, e
	}
	if e = s.transferActor(ctx, snap, user, false); e != nil {
		return nil, nil, e
	}
	r, e := s.resolveSnapshot(ctx, snap, user, accessChild(node), "db_browse", false)
	if e != nil {
		return nil, nil, e
	}
	extension, e := transferExtension(r)
	if e != nil {
		r.release()
		return nil, nil, e
	}
	if e = s.access.verifyNative(ctx, snap.connection, snap.policy, user, r.profileID, r.driver, r.config); e != nil {
		r.release()
		return nil, nil, e
	}
	return r, extension, nil
}
func (s *Service) RawCapabilities(ctx context.Context, id, user string, node *string) (rawtransfer.RawCapabilities, error) {
	r, driver, e := s.transferMetadata(ctx, id, user, node)
	if e != nil {
		return rawtransfer.RawCapabilities{}, e
	}
	defer r.release()
	value, e := model.RunWithLifecycle(ctx, r.config, func(run context.Context) (rawtransfer.RawCapabilities, error) {
		return driver.RawCapabilities(run, r.config)
	})
	if e == nil {
		e = s.Authorize(ctx, id, user, node, "db_browse")
	}
	return value, e
}
func (s *Service) DiscoverFormats(ctx context.Context, id, user string, node *string) ([]rawtransfer.FormatInfo, error) {
	r, driver, e := s.transferMetadata(ctx, id, user, node)
	if e != nil {
		return nil, e
	}
	defer r.release()
	value, e := model.RunWithLifecycle(ctx, r.config, func(run context.Context) ([]rawtransfer.FormatInfo, error) {
		return driver.DiscoverFormats(run, r.config)
	})
	if e == nil {
		e = s.Authorize(ctx, id, user, node, "db_browse")
	}
	return value, e
}
func transferSecretDigest(secret *string) [32]byte {
	if secret == nil {
		return sha256.Sum256([]byte{0})
	}
	return sha256.Sum256(append([]byte{1}, []byte(*secret)...))
}
func (s *Service) currentTransferSecret(ctx context.Context, snap accessSnapshot, user string, node *string, operation string) ([32]byte, string, string, error) {
	selected, e := s.access.credentialProfileWith(ctx, snap.connection, snap.policy, user, accessChild(node), operation)
	if e != nil {
		return [32]byte{}, "", "", e
	}
	profile, e := s.connections.Get(ctx, selected.ID)
	if e != nil {
		return [32]byte{}, "", "", e
	}
	if e = requireCompatibleCredential(snap.connection, profile); e != nil {
		return [32]byte{}, "", "", e
	}
	var secret *string
	if profile.SecretRef != nil {
		secret, e = s.secrets.get(*profile.SecretRef, false)
		if e != nil {
			return [32]byte{}, "", "", e
		}
	}
	parsed, e := dbconfig.Parse(profile, secret)
	if e != nil {
		return [32]byte{}, "", "", e
	}
	if e = s.resolveTLSClientKey(&parsed, false); e != nil {
		return [32]byte{}, "", "", e
	}
	return transferSecretDigest(parsed.Config.Password), model.FromConfig(parsed.Config).CacheKey(), profile.ID, nil
}

func (s *Service) rawTransferEligible(ctx context.Context, id, user, statement string, node *string, importing, confirm bool, r *resolved) error {
	snap, e := s.accessSnapshot(ctx, id)
	if e != nil {
		return e
	}
	if e = s.transferActor(ctx, snap, user, true); e != nil {
		return e
	}
	operation := "db_export"
	if importing {
		operation = "db_data"
		if e = s.authorizeSnapshot(ctx, snap, user, node, "db_data"); e != nil {
			return e
		}
		request := model.QueryRequest{Statement: statement, Node: node, ConfirmWrite: confirm}
		if e = s.executionAccessSnapshot(ctx, snap, user, request); e != nil {
			return e
		}
		if e = guardWrite(ctx, s.parser, snap.connection, request); e != nil {
			return e
		}
	} else if e = s.guardExportSnapshot(ctx, snap, user, statement, node); e != nil {
		return e
	}
	if e = s.checkResolvedScopeSnapshot(ctx, snap, user, node, operation, r); e != nil {
		return e
	}
	digest, key, profileID, e := s.currentTransferSecret(ctx, snap, user, node, operation)
	if e != nil {
		return e
	}
	if digest != transferSecretDigest(r.config.Password) || key != r.preTunnelKey || profileID != r.profileID {
		return scopeChanged()
	}
	return s.access.verifyNative(ctx, snap.connection, snap.policy, user, r.profileID, r.driver, r.config)
}
func (s *Service) runRawTransfer(ctx context.Context, id, user, statement string, node *string, importing, confirm bool, execute func(context.Context, rawtransfer.Driver, model.Config) (rawtransfer.RawResult, error)) (rawtransfer.RawResult, error) {
	operation := "db_export"
	if importing {
		operation = "db_data"
	}
	snap, e := s.accessSnapshot(ctx, id)
	if e != nil {
		return rawtransfer.RawResult{}, e
	}
	if e = s.transferActor(ctx, snap, user, true); e != nil {
		return rawtransfer.RawResult{}, e
	}
	if importing {
		if e = s.authorizeSnapshot(ctx, snap, user, node, "db_data"); e != nil {
			return rawtransfer.RawResult{}, e
		}
		request := model.QueryRequest{Statement: statement, Node: node, ConfirmWrite: confirm}
		if e = s.executionAccessSnapshot(ctx, snap, user, request); e != nil {
			return rawtransfer.RawResult{}, e
		}
		if e = guardWrite(ctx, s.parser, snap.connection, request); e != nil {
			return rawtransfer.RawResult{}, e
		}
	} else if e = s.guardExportSnapshot(ctx, snap, user, statement, node); e != nil {
		return rawtransfer.RawResult{}, e
	}
	r, e := s.resolveSnapshot(ctx, snap, user, accessChild(node), operation, false)
	if e != nil {
		return rawtransfer.RawResult{}, e
	}
	defer r.release()
	driver, e := transferExtension(r)
	if e != nil {
		return rawtransfer.RawResult{}, e
	}
	if !importing {
		r.config.Params["__read_only_execution"] = json.RawMessage(`true`)
	}
	if e = s.rawTransferEligible(ctx, id, user, statement, node, importing, confirm, r); e != nil {
		return rawtransfer.RawResult{}, e
	}
	held := r.clone()
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan struct {
		result rawtransfer.RawResult
		err    error
	}, 1)
	go func() {
		defer held.release()
		value, e := model.RunWithLifecycle(run, held.config, func(native context.Context) (rawtransfer.RawResult, error) {
			return execute(native, driver, held.config)
		})
		done <- struct {
			result rawtransfer.RawResult
			err    error
		}{value, e}
	}()
	tick := time.NewTicker(s.eligibilityTick)
	defer tick.Stop()
	// Transfer leaves own opaque query IDs and exact server-side cancellation.
	// The legacy driver Cancel path identifies SQL comments, not these IDs.
	stopNative := cancel
	for {
		select {
		case <-ctx.Done():
			stopNative()
			return rawtransfer.RawResult{}, ctx.Err()
		case output := <-done:
			if e = s.rawTransferEligible(ctx, id, user, statement, node, importing, confirm, r); e != nil {
				stopNative()
				return rawtransfer.RawResult{}, e
			}
			return output.result, output.err
		case <-tick.C:
			if e = s.rawTransferEligible(ctx, id, user, statement, node, importing, confirm, r); e != nil {
				stopNative()
				return rawtransfer.RawResult{}, e
			}
		}
	}
}
func rawImportStatement(database, table string) string {
	return "INSERT INTO " + importer.Clickhouse.Ident(database) + "." + importer.Clickhouse.Ident(table) + " VALUES"
}

type onceReadCloser struct {
	io.ReadCloser
	once sync.Once
	err  error
}

func (r *onceReadCloser) Close() error {
	r.once.Do(func() { r.err = r.ReadCloser.Close() })
	return r.err
}
func (s *Service) RawImport(ctx context.Context, id, user string, request rawtransfer.RawImportRequest, body io.ReadCloser, confirm bool) (rawtransfer.RawResult, error) {
	if nilInterface(body) {
		return rawtransfer.RawResult{}, core.Error{Kind: core.Invalid, Detail: "import body is required"}
	}
	owned := &onceReadCloser{ReadCloser: body}
	defer owned.Close()
	database, node, e := transferDatabase(request.Database)
	if e != nil {
		return rawtransfer.RawResult{}, e
	}
	request.Database = database
	request.Options.QueryID = core.NewID()
	request.Options.Settings = copyTransferSettings(request.Options.Settings)
	request.Options.NativeAssets = rawtransfer.CopyNativeCLIAssets(request.Options.NativeAssets)
	if rawtransfer.NativeCLIAssetsUseHost(request.Options.NativeAssets) {
		if e := s.RequireLocalPathAccess(ctx, id, user); e != nil {
			return rawtransfer.RawResult{}, e
		}
	}
	return s.runRawTransfer(ctx, id, user, rawImportStatement(database, request.Table), node, true, confirm, func(run context.Context, driver rawtransfer.Driver, cfg model.Config) (rawtransfer.RawResult, error) {
		stop := context.AfterFunc(run, func() { _ = owned.Close() })
		defer stop()
		return driver.RawImport(run, cfg, request, owned)
	})
}
func (s *Service) RawExport(ctx context.Context, id, user string, request rawtransfer.RawExportRequest, writer io.Writer) (rawtransfer.RawResult, error) {
	if nilInterface(writer) {
		return rawtransfer.RawResult{}, core.Error{Kind: core.Invalid, Detail: "export writer is required"}
	}
	database, node, e := transferDatabase(request.Database)
	if e != nil {
		return rawtransfer.RawResult{}, e
	}
	request.Database = database
	request.Options.QueryID = core.NewID()
	request.Options.Settings = copyTransferSettings(request.Options.Settings)
	request.Options.NativeAssets = rawtransfer.CopyNativeCLIAssets(request.Options.NativeAssets)
	if rawtransfer.NativeCLIAssetsUseHost(request.Options.NativeAssets) {
		if e := s.RequireLocalPathAccess(ctx, id, user); e != nil {
			return rawtransfer.RawResult{}, e
		}
	}
	return s.runRawTransfer(ctx, id, user, request.Statement, node, false, false, func(run context.Context, driver rawtransfer.Driver, cfg model.Config) (rawtransfer.RawResult, error) {
		return driver.RawExport(run, cfg, request, writer)
	})
}
func copyTransferSettings(settings map[string]string) map[string]string {
	if settings == nil {
		return nil
	}
	out := make(map[string]string, len(settings))
	for k, v := range settings {
		out[k] = v
	}
	return out
}

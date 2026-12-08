package sessionmanager

import (
	"context"
	"os"
	"path/filepath"
	"sync"

	"otto/internal/core"
	"otto/internal/vault"
)

type vaultRootContextKey struct{}
type vaultRootGrant struct {
	mu                                       sync.Mutex
	released                                 bool
	manager                                  *Manager
	engine                                   *vault.Engine
	workspace                                string
	id                                       int64
	registeredWorkspace, registeredCreatedAt string
	raw, canonical                           string
	directory                                os.FileInfo
}

func vaultRootDirectory(path string) (string, os.FileInfo, error) {
	if !filepath.IsAbs(path) {
		return "", nil, failure(core.Invalid, "Vault root must be an absolute directory")
	}
	real, e := filepath.EvalSymlinks(path)
	if e != nil {
		return "", nil, e
	}
	real, e = filepath.Abs(real)
	if e != nil {
		return "", nil, e
	}
	info, e := os.Stat(real)
	if e != nil {
		return "", nil, e
	}
	if !info.IsDir() {
		return "", nil, failure(core.Invalid, "Vault root is not a directory")
	}
	return real, info, nil
}
func (m *Manager) matchesVaultEngine(engine *vault.Engine) bool {
	return m != nil && m.repo != nil && m.repo.Pool() != nil && m.repo.Pool().Reader != nil && m.repo.Pool().Writer != nil && engine != nil && engine.Store() != nil && engine.Store().Pool() == m.repo.Pool()
}

// VaultRootContext grants one joined managed turn access to one actual
// registered Vault root. Public session metadata cannot mint this authority.
// The owner revokes it after every admitted turn/startup callback has joined.
func (m *Manager) VaultRootContext(ctx context.Context, engine *vault.Engine, workspace string, vaultID int64, cwd string) (context.Context, func(), error) {
	if ctx == nil {
		return nil, nil, failure(core.Invalid, "Vault root requires an owning context")
	}
	if e := ctx.Err(); e != nil {
		return nil, nil, e
	}
	if !m.matchesVaultEngine(engine) || workspace == "" {
		return nil, nil, failure(core.Invalid, "Vault root requires the actual shared Vault and workspace")
	}
	record, e := engine.GetScoped(ctx, workspace, vaultID)
	if e != nil {
		return nil, nil, e
	}
	real, info, e := vaultRootDirectory(record.RootPath)
	if e != nil {
		return nil, nil, failure(core.Invalid, "Vault root is unavailable: "+e.Error())
	}
	if cwd != record.RootPath && cwd != real {
		return nil, nil, failure(core.Invalid, "Vault turn cwd must be the registered root")
	}
	cwdReal, cwdInfo, e := vaultRootDirectory(cwd)
	if e != nil || cwdReal != real || !os.SameFile(info, cwdInfo) {
		return nil, nil, failure(core.Invalid, "Vault turn cwd does not identify the registered directory")
	}
	g := &vaultRootGrant{manager: m, engine: engine, workspace: workspace, id: vaultID, registeredWorkspace: record.WSID, registeredCreatedAt: record.CreatedAt, raw: record.RootPath, canonical: real, directory: info}
	release := func() { g.mu.Lock(); g.released = true; g.mu.Unlock() }
	return context.WithValue(ctx, vaultRootContextKey{}, g), release, nil
}

// A present invalid grant is rejected rather than falling through to the public
// cwd policy: a moved/replaced root may now resolve outside its original guard.
func (m *Manager) vaultRoot(ctx context.Context, workspace, cwd string) (string, error) {
	if ctx == nil {
		return "", nil
	}
	g, _ := ctx.Value(vaultRootContextKey{}).(*vaultRootGrant)
	if g == nil {
		return "", nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	deny := func() (string, error) {
		return "", failure(core.Invalid, "Vault root authority is no longer valid for this managed turn")
	}
	if ctx.Err() != nil || g.released || g.manager != m || g.workspace != workspace || !m.matchesVaultEngine(g.engine) || (cwd != g.raw && cwd != g.canonical) {
		return deny()
	}
	record, e := g.engine.GetScoped(ctx, workspace, g.id)
	if e != nil || record.RootPath != g.raw || record.WSID != g.registeredWorkspace || record.CreatedAt != g.registeredCreatedAt {
		return deny()
	}
	real, info, e := vaultRootDirectory(record.RootPath)
	if e != nil || real != g.canonical || !os.SameFile(info, g.directory) {
		return deny()
	}
	cwdReal, cwdInfo, e := vaultRootDirectory(cwd)
	if e != nil || cwdReal != g.canonical || !os.SameFile(cwdInfo, g.directory) {
		return deny()
	}
	return g.canonical, nil
}

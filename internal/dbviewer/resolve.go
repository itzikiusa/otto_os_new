package dbviewer

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"otto/internal/access"
	"otto/internal/connectionsrepo"
	"otto/internal/dbconfig"
	"otto/internal/dbdrivers/model"
)

type accessSnapshot struct {
	connection connectionsrepo.Connection
	policy     access.AccessPolicy
}

func (s *Service) accessSnapshot(ctx context.Context, id string) (accessSnapshot, error) {
	c, e := s.connections.Get(ctx, id)
	if e != nil {
		return accessSnapshot{}, e
	}
	p, e := s.access.policy(ctx, id)
	return accessSnapshot{c, p}, e
}

type resolved struct {
	driver       model.Driver
	config       model.Config
	profileID    string
	preTunnelKey string
	tunnel       *tunnelLease
	operation    *operationLease
}

func (r *resolved) release() {
	if r != nil {
		r.tunnel.release()
		r.operation.release()
	}
}
func (s *Service) resolve(ctx context.Context, connection, user string, child *string, operation string, completion bool) (*resolved, error) {
	snap, e := s.accessSnapshot(ctx, connection)
	if e != nil {
		return nil, e
	}
	return s.resolveSnapshot(ctx, snap, user, child, operation, completion)
}
func (s *Service) resolveSnapshot(ctx context.Context, snap accessSnapshot, user string, child *string, operation string, completion bool) (out *resolved, err error) {
	owned, operationLease, e := s.operations.admit(ctx)
	if e != nil {
		return nil, e
	}
	ctx = owned
	defer func() {
		if err != nil {
			operationLease.release()
		}
	}()
	logical := snap.connection
	token, e := s.lifecycles.admit(logical.ID)
	if e != nil {
		return nil, e
	}
	selection, e := s.access.credentialProfileWith(ctx, logical, snap.policy, user, child, operation)
	if e != nil {
		return nil, e
	}
	profile := logical
	if selection.ID != logical.ID {
		profile, e = s.connections.Get(ctx, selection.ID)
		if e != nil {
			return nil, e
		}
		if e = requireCompatibleCredential(logical, profile); e != nil {
			return nil, e
		}
	}
	var secret *string
	if profile.SecretRef != nil {
		secret, e = s.secrets.get(*profile.SecretRef, completion)
		if e != nil {
			return nil, e
		}
	}
	parsed, e := dbconfig.Parse(profile, secret)
	if e != nil {
		return nil, e
	}
	if e = s.resolveTLSClientKey(&parsed, completion); e != nil {
		return nil, e
	}
	driver, e := s.registry.Get(parsed.Config.Engine)
	if e != nil {
		return nil, e
	}
	cfg := model.FromConfig(parsed.Config)
	cfg.Lifecycle = token
	preTunnelKey := cfg.CacheKey()
	if selection.Scope != nil {
		scope := fmt.Sprintf("%s:%s:%s:%t", *selection.Scope, cfg.CacheKey(), logical.Environment.String(), logical.ReadOnly)
		cfg.Params["__access_scope"], _ = json.Marshal(scope)
		if operation == "db_query" || operation == "db_export" {
			cfg.Params["__read_only_execution"] = json.RawMessage(`true`)
		}
	}
	var tunnel *tunnelLease
	defer func() {
		if err != nil {
			tunnel.release()
		}
	}()
	if parsed.SSH != nil {
		tunnel, e = s.tunnels.get(ctx, logical.ID, *parsed.SSH, cfg)
		if e != nil {
			return nil, e
		}
		rewriteTunnel(&cfg, tunnel.tunnel())
	}
	if scoped, ok := driver.(interface {
		BindSavedPoolOwner(model.Config, string) model.Config
	}); ok {
		owner := fmt.Sprintf("%s\x00%s\x00%s\x00%d", logical.ID, user, selection.ID, snap.policy.Revision)
		cfg = scoped.BindSavedPoolOwner(cfg, owner)
	}
	key := cfg.CacheKey()
	owner := logical.ID
	if cfg.Params["__access_scope"] != nil {
		childText := ""
		if child != nil {
			childText = *child
		}
		owner = logical.ID + "\x00" + user + "\x00" + operation + "\x00" + childText
	}
	var captured model.Driver
	var oldKey string
	s.lifecycles.mu.Lock()
	if e = token.Check(); e != nil {
		s.lifecycles.mu.Unlock()
		return nil, e
	}
	old, existed := s.active[owner]
	s.active[owner] = activeDriver{engine: cfg.Engine, key: key, driver: driver}
	if existed && old.key != key {
		captured = old.driver.Detach(old.key)
		oldKey = old.key
	}
	s.lifecycles.mu.Unlock()
	if captured != nil {
		go runClosePhase(5*time.Second, []func(context.Context){func(run context.Context) { captured.Close(run, oldKey) }})
	}
	return &resolved{driver: driver, config: cfg, profileID: selection.ID, preTunnelKey: preTunnelKey, tunnel: tunnel, operation: operationLease}, nil
}

func (r *resolved) clone() *resolved {
	if r == nil {
		return nil
	}
	out := *r
	out.operation = r.operation.retain()
	out.tunnel = r.tunnel.clone()
	out.config.Params = make(map[string]json.RawMessage, len(r.config.Params))
	for key, value := range r.config.Params {
		out.config.Params[key] = append(json.RawMessage(nil), value...)
	}
	out.config.User = clonePointer(r.config.User)
	out.config.Password = clonePointer(r.config.Password)
	out.config.Database = clonePointer(r.config.Database)
	out.config.TLS.CACert = clonePointer(r.config.TLS.CACert)
	out.config.TLS.ClientCert = clonePointer(r.config.TLS.ClientCert)
	out.config.TLS.ClientKey = clonePointer(r.config.TLS.ClientKey)
	out.config.TLS.ClientKeyRef = clonePointer(r.config.TLS.ClientKeyRef)
	out.config.TLS.ServerName = clonePointer(r.config.TLS.ServerName)
	return &out
}

func (s *Service) resolveTLSClientKey(parsed *dbconfig.ParsedProfile, completion bool) error {
	if parsed == nil || (parsed.Config.TLS.ClientKey != nil && *parsed.Config.TLS.ClientKey != "") {
		return nil
	}
	if parsed.Config.TLS.ClientKeyRef == nil || *parsed.Config.TLS.ClientKeyRef == "" {
		return nil
	}
	key, e := s.secrets.get(*parsed.Config.TLS.ClientKeyRef, completion)
	if e != nil {
		return e
	}
	if key != nil && *key != "" {
		parsed.Config.TLS.ClientKey = key
	}
	return nil
}

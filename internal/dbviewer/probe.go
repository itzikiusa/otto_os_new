package dbviewer

import (
	"context"
	"encoding/json"
	"time"

	"otto/internal/chronotime"
	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"otto/internal/dbconfig"
	"otto/internal/dbdrivers/model"
)

func (s *Service) Test(ctx context.Context, id, user string) (model.TestResult, error) {
	r, e := s.resolve(ctx, id, user, nil, "configure", false)
	if e != nil {
		return model.TestResult{}, e
	}
	defer r.release()
	return model.RunWithLifecycle(ctx, r.config, func(run context.Context) (model.TestResult, error) { return r.driver.Test(run, r.config) })
}
func (s *Service) TestSavedConfig(ctx context.Context, id, user string, kind connectionsrepo.ConnectionKind, params json.RawMessage, secret *string) (model.TestResult, error) {
	current, e := s.access.users.Get(ctx, user)
	if e != nil {
		return model.TestResult{}, e
	}
	if current.Disabled || !current.IsRoot {
		return model.TestResult{}, core.Error{Kind: core.Forbidden, Detail: "testing saved credentials against proposed settings requires root"}
	}
	if e = s.Authorize(ctx, id, user, nil, "configure"); e != nil {
		return model.TestResult{}, e
	}
	c, e := s.connections.Get(ctx, id)
	if e != nil {
		return model.TestResult{}, e
	}
	if c.Kind != kind {
		return model.TestResult{}, core.Error{Kind: core.Invalid, Detail: "connection kind cannot change"}
	}
	if secret == nil && c.SecretRef != nil {
		secret, e = s.secrets.get(*c.SecretRef, false)
		if e != nil {
			return model.TestResult{}, e
		}
	}
	var savedClientKey *string
	if savedParsed, pe := dbconfig.Parse(c, nil); pe == nil {
		if savedParsed.Config.TLS.ClientKey != nil && *savedParsed.Config.TLS.ClientKey != "" {
			savedClientKey = savedParsed.Config.TLS.ClientKey
		} else if savedParsed.Config.TLS.ClientKeyRef != nil && *savedParsed.Config.TLS.ClientKeyRef != "" {
			savedClientKey, e = s.secrets.get(*savedParsed.Config.TLS.ClientKeyRef, false)
			if e != nil {
				return model.TestResult{}, e
			}
		}
	}
	return s.testConfigWithClientKey(ctx, kind, params, secret, savedClientKey)
}
func (s *Service) TestConfig(ctx context.Context, kind connectionsrepo.ConnectionKind, params json.RawMessage, secret *string) (model.TestResult, error) {
	return s.testConfigWithClientKey(ctx, kind, params, secret, nil)
}
func (s *Service) testConfigWithClientKey(ctx context.Context, kind connectionsrepo.ConnectionKind, params json.RawMessage, secret, savedClientKey *string) (model.TestResult, error) {
	c := connectionsrepo.Connection{ID: "unsaved-test", Name: "unsaved-test", Kind: kind, Params: params, CreatedBy: "unsaved-test", CreatedAt: chronotime.Now()}
	parsed, e := dbconfig.Parse(c, secret)
	if e != nil {
		return model.TestResult{}, e
	}
	if savedClientKey != nil && *savedClientKey != "" &&
		parsed.Config.TLS.Enabled() &&
		parsed.Config.TLS.ClientKey == nil &&
		parsed.Config.TLS.ClientCert != nil && *parsed.Config.TLS.ClientCert != "" {
		parsed.Config.TLS.ClientKey = savedClientKey
	}
	driver, e := s.registry.Get(parsed.Config.Engine)
	if e != nil {
		return model.TestResult{}, e
	}
	cfg := model.FromConfig(parsed.Config)
	cfg.Params["__ephemeral_probe"], _ = json.Marshal(core.NewID())
	if parsed.SSH != nil {
		tunnel, e := s.tunnels.open(ctx, *parsed.SSH, cfg)
		if e != nil {
			return model.TestResult{}, e
		}
		defer tunnel.Close()
		rewriteTunnel(&cfg, tunnel)
	}
	probeKey := cfg.CacheKey()
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		driver.Close(closeCtx, probeKey)
	}()
	return driver.Test(ctx, cfg)
}
func rewriteTunnel(cfg *model.Config, native databaseTunnel) {
	if cfg.Engine == model.Mongodb {
		cfg.Params["__socks_port"], _ = json.Marshal(native.LocalPort())
		return
	}
	cfg.Params["__tunnel_host"], _ = json.Marshal(cfg.Host)
	cfg.Params["__tunnel_port"], _ = json.Marshal(cfg.Port)
	cfg.Host = native.LocalHost()
	cfg.Port = native.LocalPort()
}

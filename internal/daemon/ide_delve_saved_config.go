package daemon

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"

	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/filesystemhttp"
)

const loadSavedDelveConfigurationSQL = `SELECT runner, target_path, cwd, sdk_path, env_file, inherit_shell_env, args_json, env_overrides_json
	FROM ide_run_configs WHERE id=? AND project_key=? AND target_kind='local' AND COALESCE(connection_id,'')=''`

// The toolbar launch fields must match their rooted saved row. The source
// planner separately checks that any SDK match the host-selected compiler.
func (c *localDebugController) validateSavedDelveConfiguration(ctx context.Context, actor auth.Context, in localDebugStart, grant filesystemhttp.IDELocalDebugGrant) error {
	if c.store == nil {
		return core.Error{Kind: core.Upstream, Detail: "saved Debug configuration store is unavailable"}
	}
	var runner, argsJSON, envJSON string
	var target, cwd, sdk, envFile sql.NullString
	var inherit int64
	err := c.store.Reader.QueryRowContext(ctx, loadSavedDelveConfigurationSQL, in.ConfigID, "local:"+grant.Root).Scan(
		&runner, &target, &cwd, &sdk, &envFile, &inherit, &argsJSON, &envJSON)
	if errors.Is(err, sql.ErrNoRows) {
		return core.Error{Kind: core.NotFound, Detail: "saved Debug configuration is not available for the selected project"}
	}
	if err != nil {
		return err
	}
	if (runner != "go_run" && runner != "custom") || target.String == "" || inherit != 0 || envFile.String != "" {
		return core.Error{Kind: core.Invalid, Detail: "saved configuration must name a local Go program with shell inheritance off"}
	}

	var args []string
	var env map[string]string
	if json.Unmarshal([]byte(argsJSON), &args) != nil || json.Unmarshal([]byte(envJSON), &env) != nil {
		return core.Error{Kind: core.Invalid, Detail: "invalid stored Debug configuration fields"}
	}
	// For a tool runner the stored argv describes the Go tool itself. The
	// installed IDE sends only program arguments to Delve on the launch plan.
	if runner == "go_run" {
		args = nil
	} else if len(args) != 0 && args[0] == target.String {
		args = args[1:]
	}
	for key := range env {
		if strings.HasPrefix(key, "__otto_") {
			delete(env, key)
		}
	}
	plannedCWD := cwd.String
	if plannedCWD == "" {
		plannedCWD = grant.Root
	}
	saved, err := c.authority.AuthorizeLocalDebug(ctx, actor.EffectiveUser, grant.Root, target.String, plannedCWD, nil)
	if err != nil {
		return err
	}
	if saved.Program != grant.Program || saved.CWD != grant.CWD || strings.TrimSpace(in.SDKPath) != strings.TrimSpace(sdk.String) ||
		!slices.Equal(in.Args, args) || !maps.Equal(in.Env, env) {
		return core.Error{Kind: core.Conflict, Detail: "saved Debug configuration changed or no longer matches the launch"}
	}
	return nil
}

package filesystemhttp

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"

	"otto/internal/auth"
	"otto/internal/core"
)

type ideRunConfigSave struct {
	Target *struct {
		Kind            string   `json:"kind"`
		Root            string   `json:"root"`
		ConnectionID    string   `json:"connection_id"`
		AdditionalRoots []string `json:"additional_roots"`
		ProjectFolders  []string `json:"project_folders"`
	} `json:"target"`
	ideSavedRunConfig
}

func (h *handler) serveIDESaveRunConfig(w http.ResponseWriter, r *http.Request, actor auth.Context) {
	if !auth.RootAuthority(r.Context(), actor.EffectiveUser) {
		problem(w, r, auth.RootRefusal(r.Context()))
		return
	}
	var fields map[string]json.RawMessage
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	if err := decoder.Decode(&fields); err != nil || fields == nil || decoder.Decode(new(any)) != io.EOF {
		problem(w, r, invalid("invalid run configuration request"))
		return
	}
	req, err := decodeIDERunConfigSave(fields)
	if err != nil {
		problem(w, r, err)
		return
	}
	if target := req.Target; target == nil || (target.Kind != "" && target.Kind != "local") ||
		strings.TrimSpace(target.ConnectionID) != "" {
		problem(w, r, invalid("only local run configurations are supported"))
		return
	}
	if strings.ContainsFunc(req.Target.Root, unicode.IsControl) {
		problem(w, r, invalid("target root contains control characters"))
		return
	}
	project, err := h.openIDEProject(r.Context(), actor.EffectiveUser, req.Target.Root, true)
	if err != nil {
		problem(w, r, err)
		return
	}
	defer project.dir.Close()
	for _, path := range slices.Concat(req.Target.AdditionalRoots, req.Target.ProjectFolders) {
		if strings.ContainsFunc(path, unicode.IsControl) {
			problem(w, r, invalid("additional_roots entry contains control characters"))
			return
		}
		if strings.TrimSpace(path) == "" || path == req.Target.Root {
			continue
		}
		root, err := h.openIDEProject(r.Context(), actor.EffectiveUser, path, true)
		if err != nil {
			problem(w, r, err)
			return
		}
		_ = root.dir.Close()
	}
	if err := h.saveIDERunConfig(r.Context(), project.path, &req.ideSavedRunConfig, fields); err != nil {
		problem(w, r, err)
		return
	}
	respond(w, r, http.StatusOK, struct {
		Config ideSavedRunConfig `json:"config"`
	}{req.ideSavedRunConfig})
}

func decodeIDERunConfigSave(fields map[string]json.RawMessage) (ideRunConfigSave, error) {
	for canonical, aliases := range map[string][]string{
		"cwd": {"working_dir"}, "env_overrides": {"env"}, "toolchain_id": {"toolchainId"},
		"compound_configs": {"compound_ids", "compoundConfigs"},
	} {
		for _, alias := range aliases {
			raw, present := fields[alias]
			if !present {
				continue
			}
			if _, present := fields[canonical]; present {
				return ideRunConfigSave{}, invalid("duplicate field `" + canonical + "`")
			}
			fields[canonical] = raw
			delete(fields, alias)
		}
	}
	req := ideRunConfigSave{ideSavedRunConfig: ideSavedRunConfig{InheritShellEnv: true}}
	body, err := json.Marshal(fields)
	if err != nil || json.Unmarshal(body, &req) != nil {
		return req, invalid("invalid run configuration request")
	}
	if strings.TrimSpace(req.Name) == "" {
		return req, invalid("run configuration name cannot be empty")
	}
	for name := range req.EnvOverrides {
		if strings.HasPrefix(name, "__otto_") {
			return req, invalid("reserved environment variable key '" + name + "'")
		}
	}
	if req.Runner, err = canonicalIDEDebugRunner(req.Runner); err != nil {
		return req, err
	}
	if req.Args == nil {
		req.Args = []string{}
	}
	if req.CompoundConfigs == nil {
		req.CompoundConfigs = []string{}
	}
	if req.EnvOverrides == nil {
		req.EnvOverrides = map[string]string{}
	}
	req.AutoDetected = false
	return req, nil
}

func canonicalIDEDebugRunner(runner string) (string, error) {
	if name, ok := map[string]string{
		"": "custom", "go": "go_run", "junit": "java_junit", "java": "java_main",
		"cargo": "cargo_run", "zig": "zig_run", "gtest": "ctest", "catch2": "ctest",
		"cpp": "cpp_run", "c": "cpp_run", "ue": "unreal", "ubt": "unreal",
		"dotnet": "dotnet_run", "npm_script": "npm", "sh": "shell", "bash": "shell",
		"ios": "xcode", "dart": "flutter", "expo": "react_native", "rn": "react_native",
	}[runner]; ok {
		return name, nil
	}
	switch runner {
	case "go_build", "go_test", "go_run", "java_junit", "java_main", "maven", "gradle",
		"cargo_test", "cargo_run", "zig_build", "zig_test", "zig_run", "cmake", "ctest", "cpp_run",
		"make", "meson", "unreal", "dotnet_build", "dotnet_test", "dotnet_run",
		"node", "npm", "vitest", "jest", "playwright", "karma", "pytest", "python", "shell",
		"xcode", "flutter", "react_native", "kotest", "unity_attach", "compound", "custom":
		return runner, nil
	default:
		return "", invalid("unsupported run configuration runner")
	}
}

const ideSaveRunConfigSQL = `INSERT INTO ide_run_configs (
	id, project_key, target_kind, connection_id, root_path, name, runner, command,
	args_json, build_flags_json, cwd, env_overrides_json, env_file, inherit_shell_env,
	sdk_path, toolchain_id, before_launch, target_path, test_filter, compound_ids_json,
	maven_profiles_json, spring_profiles_json, skip_tests, offline, created_at, updated_at
) VALUES (?, ?, 'local', NULL, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
	target_kind=excluded.target_kind, connection_id=excluded.connection_id, root_path=excluded.root_path,
	name=excluded.name, runner=excluded.runner, command=excluded.command, args_json=excluded.args_json,
	build_flags_json=excluded.build_flags_json, cwd=excluded.cwd, env_overrides_json=excluded.env_overrides_json,
	env_file=excluded.env_file, inherit_shell_env=excluded.inherit_shell_env, sdk_path=excluded.sdk_path,
	toolchain_id=excluded.toolchain_id, before_launch=excluded.before_launch, target_path=excluded.target_path,
	test_filter=excluded.test_filter, compound_ids_json=excluded.compound_ids_json,
	maven_profiles_json=excluded.maven_profiles_json, spring_profiles_json=excluded.spring_profiles_json,
	skip_tests=excluded.skip_tests, offline=excluded.offline, updated_at=excluded.updated_at
WHERE ide_run_configs.project_key=excluded.project_key
	AND ide_run_configs.target_kind='local' AND COALESCE(ide_run_configs.connection_id,'')=''`

func (h *handler) saveIDERunConfig(ctx context.Context, root string, config *ideSavedRunConfig, fields map[string]json.RawMessage) error {
	store := h.o.IDEState
	key := "local:" + root
	if strings.TrimSpace(config.ID) == "" || strings.HasPrefix(config.ID, "auto:") {
		config.ID = "rc_" + core.NewID()
	}
	_, hasCoverage := fields["coverage"]
	_, hasCompound := fields["compound_configs"]
	_, hasToolchain := fields["toolchain_id"]
	return store.WithWrite(ctx, func(tx *sql.Tx) error {
		if !store.IsExistingRelease() {
			var hasTable bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_schema
				WHERE type='table' AND name='ide_run_configs')`).Scan(&hasTable); err != nil {
				return err
			}
			if !hasTable {
				return core.Error{Kind: core.Upstream, Detail: "saved run configurations are unavailable for this profile"}
			}
		}
		if !hasCoverage || !hasCompound || !hasToolchain {
			var oldEnv, oldCompound string
			var oldToolchain *string
			err := tx.QueryRowContext(ctx, `SELECT env_overrides_json, compound_ids_json, toolchain_id
				FROM ide_run_configs WHERE id=? AND project_key=? AND target_kind='local' AND COALESCE(connection_id,'')=''`, config.ID, key).Scan(&oldEnv, &oldCompound, &oldToolchain)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if err == nil {
				if !hasCoverage {
					raw := decodeIDEJSON(oldEnv, map[string]string{})["__otto_coverage__"]
					config.Coverage = raw == "1" || strings.EqualFold(raw, "true")
				}
				if !hasCompound {
					config.CompoundConfigs = decodeIDEJSON(oldCompound, []string{})
				}
				if !hasToolchain {
					config.ToolchainID = oldToolchain
				}
			}
		}
		storedEnv := make(map[string]string, len(config.EnvOverrides)+1)
		for name, value := range config.EnvOverrides {
			storedEnv[name] = value
		}
		if config.Coverage {
			storedEnv["__otto_coverage__"] = "1"
		}
		now := time.Now().UTC().Format(time.RFC3339Nano)
		result, err := tx.ExecContext(ctx, ideSaveRunConfigSQL,
			config.ID, key, root, strings.TrimSpace(config.Name), config.Runner, trimIDEOptional(config.Command),
			encodeIDEJSON(config.Args), encodeIDESavedStringList(config.BuildFlags), trimIDEOptional(config.Cwd),
			encodeIDEJSON(storedEnv), trimIDEOptional(config.EnvFile), config.InheritShellEnv,
			trimIDEOptional(config.SDKPath), trimIDEOptional(config.ToolchainID), trimIDEOptional(config.BeforeLaunch),
			trimIDEOptional(config.TargetPath), trimIDEOptional(config.TestFilter), encodeIDEJSON(config.CompoundConfigs),
			encodeIDESavedStringList(config.MavenProfiles), encodeIDESavedStringList(config.SpringProfiles),
			config.SkipTests, config.Offline, now, now)
		if err != nil {
			return err
		}
		count, err := result.RowsAffected()
		if err == nil && count == 0 {
			return forbidden("run configuration '" + config.ID + "' belongs to another workspace")
		}
		return err
	})
}

func trimIDEOptional(value *string) *string {
	if value == nil {
		return nil
	}
	clean := strings.TrimSpace(*value)
	if clean == "" {
		return nil
	}
	return &clean
}

func encodeIDESavedStringList(values []string) string {
	if len(values) == 0 {
		return "[]"
	}
	return encodeIDEJSON(values)
}

func encodeIDEJSON(value any) string {
	// Callers supply only decoded string slices and maps.
	bytes, _ := json.Marshal(value)
	return string(bytes)
}

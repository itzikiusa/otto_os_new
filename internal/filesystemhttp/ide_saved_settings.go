package filesystemhttp

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"otto/internal/auth"
	"otto/internal/identity"
)

type ideSavedSettings struct {
	Env                   ideSavedEnvironment `json:"env"`
	Configs               []ideSavedRunConfig `json:"configs"`
	DetectedConfigs       []ideSavedRunConfig `json:"detected_configs"`
	PythonVenvs           []json.RawMessage   `json:"python_venvs"`
	DotenvFiles           []string            `json:"dotenv_files"`
	EffectiveEnv          map[string]string   `json:"effective_env"`
	storedAdditionalRoots []string
}

type ideSavedEnvironment struct {
	JavaHome          *string             `json:"java_home,omitempty"`
	GoRoot            *string             `json:"go_root,omitempty"`
	RustToolchain     *string             `json:"rust_toolchain,omitempty"`
	NodeHome          *string             `json:"node_home,omitempty"`
	PythonInterpreter *string             `json:"python_interpreter,omitempty"`
	DotenvPath        *string             `json:"dotenv_path,omitempty"`
	ExtraPath         *string             `json:"extra_path,omitempty"`
	InheritShellEnv   bool                `json:"inherit_shell_env"`
	AdditionalRoots   []string            `json:"additional_roots,omitempty"`
	EnvVars           []ideSavedEnvVar    `json:"env_vars"`
	ModuleSDKs        map[string]string   `json:"module_sdks"`
	GoBuildTags       []string            `json:"go_build_tags"`
	ModuleGoBuildTags map[string][]string `json:"module_go_build_tags"`
}

type ideSavedEnvVar struct {
	Key       string  `json:"key"`
	Value     *string `json:"value,omitempty"`
	Secret    bool    `json:"secret"`
	HasSecret bool    `json:"has_secret"`
}

type ideSavedRunConfig struct {
	ID              string            `json:"id"`
	Name            string            `json:"name"`
	Runner          string            `json:"runner"`
	Command         *string           `json:"command,omitempty"`
	Args            []string          `json:"args"`
	BuildFlags      []string          `json:"build_flags,omitempty"`
	Cwd             *string           `json:"cwd,omitempty"`
	EnvOverrides    map[string]string `json:"env_overrides"`
	EnvFile         *string           `json:"env_file,omitempty"`
	InheritShellEnv bool              `json:"inherit_shell_env"`
	SDKPath         *string           `json:"sdk_path,omitempty"`
	ToolchainID     *string           `json:"toolchain_id,omitempty"`
	BeforeLaunch    *string           `json:"before_launch,omitempty"`
	TargetPath      *string           `json:"target_path,omitempty"`
	TestFilter      *string           `json:"test_filter,omitempty"`
	CompoundConfigs []string          `json:"compound_configs"`
	AutoDetected    bool              `json:"auto_detected"`
	MavenProfiles   []string          `json:"maven_profiles,omitempty"`
	SpringProfiles  []string          `json:"spring_profiles,omitempty"`
	SkipTests       bool              `json:"skip_tests"`
	Offline         bool              `json:"offline"`
	Coverage        bool              `json:"coverage"`
}

func (h *handler) serveIDESavedSettings(w http.ResponseWriter, r *http.Request, actor auth.Context) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		queryError(w, r, "invalid IDE target query")
		return
	}
	for _, name := range []string{"kind", "root", "workspace_id", "connection_id", "mode"} {
		if len(q[name]) > 1 {
			queryError(w, r, "duplicate field `"+name+"`")
			return
		}
	}
	if kind := q.Get("kind"); (kind != "" && kind != "local") || strings.TrimSpace(q.Get("connection_id")) != "" {
		problem(w, r, invalid("only local IDE settings are supported"))
		return
	}
	user := actor.EffectiveUser
	user.IsRoot = auth.RootAuthority(r.Context(), user)
	project, err := h.openIDEProject(r.Context(), user, q.Get("root"), false)
	if err != nil {
		problem(w, r, err)
		return
	}
	defer project.dir.Close()
	settings, err := h.readIDESavedSettings(r.Context(), user, project.path)
	if err != nil {
		problem(w, r, err)
		return
	}
	h.projectEnvironmentRoots(r.Context(), user, project.path, &settings.Env, settings.storedAdditionalRoots)
	respond(w, r, http.StatusOK, settings)
}

// Stored roots are metadata. The current actor must independently be able
// to open every projected attachment.
func (h *handler) projectEnvironmentRoots(ctx context.Context, user identity.User, root string, env *ideSavedEnvironment, stored []string) {
	seen := map[string]bool{root: true}
	for _, candidate := range stored {
		if candidate == "" || seen[candidate] {
			continue
		}
		secondary, err := h.openIDEProject(ctx, user, candidate, false)
		if err != nil {
			continue
		}
		_ = secondary.dir.Close()
		if !seen[secondary.path] {
			env.AdditionalRoots = append(env.AdditionalRoots, secondary.path)
			seen[secondary.path] = true
		}
	}
}

func (h *handler) readIDESavedSettings(ctx context.Context, user identity.User, root string) (ideSavedSettings, error) {
	out := ideSavedSettings{
		Env:     defaultIDESavedEnvironment(),
		Configs: []ideSavedRunConfig{}, DetectedConfigs: []ideSavedRunConfig{},
		PythonVenvs: []json.RawMessage{}, DotenvFiles: []string{}, EffectiveEnv: map[string]string{},
	}
	store := h.o.IDEState
	tx, err := store.Reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	if !store.IsExistingRelease() {
		// Older rewrite profiles may lack both settings tables.
		// An incomplete schema still fails the actual query below.
		var haveTables bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_schema
			WHERE type='table' AND name IN ('ide_project_environments','ide_run_configs'))`).Scan(&haveTables); err != nil {
			return out, err
		}
		if !haveTables {
			return out, nil
		}
	}
	saved, err := readIDEProjectEnvironment(ctx, tx, user, root)
	if err != nil {
		return out, err
	}
	out.Env, out.storedAdditionalRoots = saved.env, saved.roots

	rows, err := tx.QueryContext(ctx, `SELECT id, name, runner, command, args_json, build_flags_json, cwd,
		env_overrides_json, env_file, inherit_shell_env <> 0, sdk_path, toolchain_id, before_launch,
		target_path, test_filter, compound_ids_json, maven_profiles_json, spring_profiles_json, skip_tests <> 0, offline <> 0
		FROM ide_run_configs WHERE project_key=? AND target_kind='local' AND COALESCE(connection_id,'')=''
		ORDER BY created_at ASC, name ASC`, "local:"+root)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var config ideSavedRunConfig
		var args, flags, env, compound, maven, spring string
		if err := rows.Scan(&config.ID, &config.Name, &config.Runner, &config.Command, &args, &flags, &config.Cwd,
			&env, &config.EnvFile, &config.InheritShellEnv, &config.SDKPath, &config.ToolchainID, &config.BeforeLaunch,
			&config.TargetPath, &config.TestFilter, &compound, &maven, &spring, &config.SkipTests, &config.Offline); err != nil {
			return out, err
		}
		config.Args = decodeIDEJSON(args, []string{})
		config.BuildFlags = decodeIDEJSON(flags, []string(nil))
		config.EnvOverrides = decodeIDEJSON(env, map[string]string{})
		config.CompoundConfigs = decodeIDEJSON(compound, []string{})
		config.MavenProfiles = decodeIDEJSON(maven, []string(nil))
		config.SpringProfiles = decodeIDEJSON(spring, []string(nil))
		value := config.EnvOverrides["__otto_coverage__"]
		config.Coverage = value == "1" || strings.EqualFold(value, "true")
		for name := range config.EnvOverrides {
			if strings.HasPrefix(name, "__otto_") {
				delete(config.EnvOverrides, name)
			}
		}
		out.Configs = append(out.Configs, config)
	}
	return out, rows.Err()
}

// Stored JSON predates the Go reader. A malformed optional value keeps the
// predecessor's empty default instead of partially decoding a launch config.
func decodeIDEJSON[T any](raw string, fallback T) T {
	var value T
	if strings.TrimSpace(raw) == "null" || json.Unmarshal([]byte(raw), &value) != nil {
		return fallback
	}
	return value
}

type storedIDEEnvironment struct {
	env       ideSavedEnvironment
	roots     []string
	ambiguous bool
}

func defaultIDESavedEnvironment() ideSavedEnvironment {
	return ideSavedEnvironment{
		InheritShellEnv: true, EnvVars: []ideSavedEnvVar{},
		ModuleSDKs: map[string]string{}, GoBuildTags: []string{}, ModuleGoBuildTags: map[string][]string{},
	}
}

func readIDEProjectEnvironment(ctx context.Context, tx *sql.Tx, user identity.User, root string) (storedIDEEnvironment, error) {
	out := storedIDEEnvironment{env: defaultIDESavedEnvironment()}
	// Workspace opens have only the primary root. Resolve its first saved
	// project in storage order, using the same snapshot as the environment.
	var folders string
	err := tx.QueryRowContext(ctx, `SELECT folders_json FROM ide_named_projects
		WHERE primary_root=? AND (? OR owner_user_id=?) ORDER BY rowid LIMIT 1`, root, user.IsRoot, user.ID).Scan(&folders)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return out, err
	}
	namedRoots := decodeIDEJSON(folders, []string(nil))
	out.roots = namedRoots
	project := &out.env
	var vars, roots string
	err = tx.QueryRowContext(ctx, `SELECT java_home, go_root, rust_toolchain, node_home, python_interpreter,
		dotenv_path, extra_path, inherit_shell_env <> 0, env_vars_json, additional_roots_json
		FROM ide_project_environments WHERE project_key=?`, "local:"+root).Scan(
		&project.JavaHome, &project.GoRoot, &project.RustToolchain, &project.NodeHome, &project.PythonInterpreter,
		&project.DotenvPath, &project.ExtraPath, &project.InheritShellEnv, &vars, &roots)
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	var entries []struct {
		Key       string  `json:"key"`
		Value     *string `json:"value"`
		Secret    bool    `json:"secret"`
		SecretRef *string `json:"secret_ref"`
	}
	var decodedRoots []string
	if err := json.Unmarshal([]byte(roots), &decodedRoots); err == nil {
		out.roots = append(decodedRoots, namedRoots...)
	} else {
		out.ambiguous = true
	}
	if err := json.Unmarshal([]byte(vars), &entries); err != nil {
		out.ambiguous = true
		return out, nil
	}
	for _, record := range entries {
		if strings.HasPrefix(record.Key, "__otto_") {
			if record.Key == "__otto_network_bridge__" || record.Key == "__otto_mobile_sdks__" {
				// The installed UI has editable fields for these values.
				// CP3's projection cannot disambiguate a default echo and a clear.
				out.ambiguous = true
			}
			if record.Value != nil && !record.Secret && record.SecretRef == nil {
				project.applySavedModuleSettings(record.Key, *record.Value)
			}
			continue
		}
		value := record.Value
		if record.Secret {
			value = nil
		}
		project.EnvVars = append(project.EnvVars, ideSavedEnvVar{
			Key: record.Key, Value: value, Secret: record.Secret, HasSecret: record.Secret && record.SecretRef != nil,
		})
	}
	return out, nil
}

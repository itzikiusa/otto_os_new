package filesystemhttp

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"time"
	"unicode"

	"otto/internal/auth"
	"otto/internal/core"
)

func (h *handler) serveIDEShellInheritanceOptOut(w http.ResponseWriter, r *http.Request, actor auth.Context) {
	ctx := r.Context()
	user := actor.EffectiveUser
	user.IsRoot = auth.RootAuthority(ctx, user)
	if !user.IsRoot {
		problem(w, r, auth.RootRefusal(ctx))
		return
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	d.UseNumber()
	value, err := readIDEEnvironmentJSON(d, 0)
	fields, object := value.(map[string]any)
	if err != nil || !object || d.Decode(new(any)) != io.EOF {
		problem(w, r, invalid("invalid IDE environment request"))
		return
	}
	inherit, present := fields["inherit_shell_env"].(bool)
	if !present || inherit {
		problem(w, r, invalid("this local environment save supports turning off login-shell inheritance"))
		return
	}
	root, targetRoots, err := ideEnvironmentSaveTarget(fields["target"])
	if err != nil {
		problem(w, r, err)
		return
	}
	project, err := h.openIDEProject(ctx, user, root, true)
	if err != nil {
		problem(w, r, err)
		return
	}
	defer project.dir.Close()
	for _, path := range targetRoots {
		if path == root || path == project.path {
			continue
		}
		extra, err := h.openIDEProject(ctx, user, path, true)
		if err != nil {
			problem(w, r, err)
			return
		}
		_ = extra.dir.Close()
	}
	delete(fields, "target")
	delete(fields, "inherit_shell_env")
	var env ideSavedEnvironment
	err = h.o.IDEState.WithWrite(ctx, func(tx *sql.Tx) error {
		key := "local:" + project.path
		saved, err := readIDEProjectEnvironment(ctx, tx, user, project.path)
		if err != nil {
			return err
		}
		if saved.ambiguous {
			return ideEnvironmentEchoConflict()
		}
		env = saved.env
		h.projectEnvironmentRoots(ctx, user, project.path, &env, saved.roots)
		if !ideEnvironmentEchoMatches(fields, env) {
			return ideEnvironmentEchoConflict()
		}
		if env.InheritShellEnv {
			if err := persistIDEShellOptOut(ctx, tx, key, project.path, time.Now().UTC()); err != nil {
				return err
			}
			env.InheritShellEnv = false
		}
		return nil
	})
	if err != nil {
		problem(w, r, err)
		return
	}
	respond(w, r, http.StatusOK, struct {
		Env ideSavedEnvironment `json:"env"`
	}{env})
}

func ideEnvironmentSaveTarget(value any) (string, []string, error) {
	target, ok := value.(map[string]any)
	if !ok || target["kind"] != "local" || target["connection_id"] != nil && target["connection_id"] != "" {
		return "", nil, invalid("login-shell inheritance opt-out requires a local IDE project")
	}
	root, ok := target["root"].(string)
	if !ok || root == "" || strings.ContainsFunc(root, unicode.IsControl) {
		return "", nil, invalid("invalid local IDE project root")
	}
	var roots []string
	for field, value := range target {
		switch field {
		case "kind", "root", "connection_id":
		case "workspace_id":
			if _, ok := value.(string); value != nil && !ok {
				return "", nil, invalid("invalid IDE workspace id")
			}
		case "additional_roots", "project_folders":
			list, ok := value.([]any)
			if value != nil && !ok || len(list) > 128 {
				return "", nil, invalid("invalid IDE project folders")
			}
			for _, item := range list {
				p, ok := item.(string)
				if !ok || p == "" || strings.ContainsFunc(p, unicode.IsControl) {
					return "", nil, invalid("invalid IDE project folder")
				}
				roots = append(roots, p)
			}
		default:
			return "", nil, invalid("unsupported IDE environment target field")
		}
	}
	return root, roots, nil
}

func ideEnvironmentEchoConflict() error {
	return core.Error{Kind: core.Conflict, Detail: "only login-shell inheritance opt-out is supported here. Reload project environment before saving it alone"}
}

// The stock form sends the complete project environment. Compare its public
// echo under the writer lock before changing the bit. Opaque storage, including
// a redacted secret's current reference, is never written from the echo.
func ideEnvironmentEchoMatches(fields map[string]any, env ideSavedEnvironment) bool {
	raw, err := json.Marshal(env)
	if err != nil {
		return false
	}
	var expected map[string]any
	if json.Unmarshal(raw, &expected) != nil {
		return false
	}
	actualVars, ok := ideEnvironmentRows(fields["env_vars"])
	expectedVars, valid := ideEnvironmentRows(expected["env_vars"])
	if !ok || !valid || !reflect.DeepEqual(actualVars, expectedVars) {
		return false
	}
	allowedEmpty := []string{
		"java_home", "go_root", "rust_toolchain", "node_home", "python_interpreter", "dotenv_path", "extra_path",
		"kotlin_home", "zig_home", "cpp_toolchain", "dotnet_root", "android_home", "flutter_root", "xcode_developer_dir",
		"additional_roots", "module_sdks", "go_build_tags", "module_go_build_tags",
	}
	for field, value := range fields {
		switch field {
		case "env_vars":
		case "network_bridge":
			if value != nil && !reflect.DeepEqual(value, map[string]any{
				"enabled": false, "k8s_cluster_id": nil, "k8s_namespace": nil, "ssh_tunnel_connection_id": nil,
				"inject_k8s_service_env": true, "containerized": false, "host_mappings": []any{},
			}) {
				return false
			}
		default:
			if !slices.Contains(allowedEmpty, field) || !equalIDEEnvironmentEcho(field, value, expected[field]) {
				return false
			}
		}
	}
	for _, field := range allowedEmpty {
		if !equalIDEEnvironmentEcho(field, fields[field], expected[field]) {
			return false
		}
	}
	return true
}

func equalIDEEnvironmentEcho(field string, actual, expected any) bool {
	// The shipped controls omit empty optional collections in some paths.
	// Treat absence as equivalent only for an expected empty value. This
	// deliberately does not reduce edits such as a string value to null.
	if actual == nil {
		switch value := expected.(type) {
		case []any:
			return len(value) == 0
		case map[string]any:
			return len(value) == 0
		}
	}
	if field == "additional_roots" && expected == nil {
		if roots, ok := actual.([]any); ok && len(roots) == 0 {
			return true
		}
	}
	return reflect.DeepEqual(actual, expected)
}

type ideEnvironmentEchoVar struct {
	secret, hasSecret bool
	value             any
}

func ideEnvironmentRows(value any) (map[string]ideEnvironmentEchoVar, bool) {
	rows, ok := value.([]any)
	if !ok {
		return nil, false
	}
	out := make(map[string]ideEnvironmentEchoVar, len(rows))
	for _, row := range rows {
		fields, ok := row.(map[string]any)
		if !ok {
			return nil, false
		}
		key, ok := fields["key"].(string)
		secret, valid := fields["secret"].(bool)
		if !ok || !valid || key == "" {
			return nil, false
		}
		if _, exists := out[key]; exists {
			return nil, false
		}
		for field := range fields {
			if field != "key" && field != "secret" && field != "has_secret" && field != "value" {
				return nil, false
			}
		}
		var hasSecret bool
		if raw, present := fields["has_secret"]; present {
			hasSecret, ok = raw.(bool)
			if !ok {
				return nil, false
			}
		}
		raw := fields["value"]
		if _, ok := raw.(string); raw != nil && (!ok || secret) {
			return nil, false
		}
		out[key] = ideEnvironmentEchoVar{secret: secret, hasSecret: hasSecret, value: raw}
	}
	return out, true
}

func persistIDEShellOptOut(ctx context.Context, tx *sql.Tx, key, root string, now time.Time) error {
	stamp := now.Format(time.RFC3339Nano)
	result, err := tx.ExecContext(ctx, `INSERT INTO ide_project_environments
		(project_key, target_kind, root_path, inherit_shell_env, created_at, updated_at)
		VALUES (?, 'local', ?, 0, ?, ?)
		ON CONFLICT(project_key) DO UPDATE SET inherit_shell_env=0, updated_at=excluded.updated_at
		WHERE ide_project_environments.target_kind='local'
		  AND COALESCE(ide_project_environments.connection_id,'')=''
		  AND ide_project_environments.inherit_shell_env <> 0`, key, root, stamp, stamp)
	if err != nil {
		return err
	}
	if affected, err := result.RowsAffected(); err != nil || affected != 1 {
		return ideEnvironmentEchoConflict()
	}
	return nil
}

// Require unique keys throughout the shipped echo so nested changes cannot
// be hidden by repeated JSON keys.
func readIDEEnvironmentJSON(d *json.Decoder, depth int) (any, error) {
	if depth > 32 {
		return nil, errors.New("IDE environment JSON nesting exceeds its limit")
	}
	value, err := d.Token()
	if err != nil {
		return nil, err
	}
	switch value {
	case json.Delim('{'):
		out := make(map[string]any)
		for d.More() {
			token, err := d.Token()
			key, ok := token.(string)
			if err != nil || !ok {
				return nil, errors.New("invalid environment object key")
			}
			if _, exists := out[key]; exists {
				return nil, errors.New("duplicate environment object key")
			}
			out[key], err = readIDEEnvironmentJSON(d, depth+1)
			if err != nil {
				return nil, err
			}
		}
		_, err := d.Token()
		return out, err
	case json.Delim('['):
		out := []any{}
		for d.More() {
			item, err := readIDEEnvironmentJSON(d, depth+1)
			if err != nil {
				return nil, err
			}
			out = append(out, item)
		}
		_, err := d.Token()
		return out, err
	}
	return value, nil
}

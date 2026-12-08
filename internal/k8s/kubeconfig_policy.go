package k8s

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"

	"github.com/goccy/go-yaml"
	"otto/internal/core"
)

const ExtraPluginsSetting = "kubeconfig_exec_plugins"

var allowedExecPlugins = []string{"aws", "aws-iam-authenticator", "gke-gcloud-auth-plugin", "kubelogin"}
var allowedExecSubcommands = []struct {
	name string
	args []string
}{{"kubectl", []string{"oidc-login", "get-token"}}, {"tsh", []string{"kube", "credentials"}}, {"doctl", []string{"kubernetes", "cluster", "kubeconfig", "exec-credential"}}, {"gcloud", []string{"config", "config-helper"}}, {"az", []string{"account", "get-access-token"}}}
var allowedExecWrappers = []string{"aws-vault", "saml2aws"}
var neverExtra = []string{"sh", "bash", "zsh", "fish", "dash", "ksh", "csh", "tcsh", "env", "xargs", "python", "python3", "node", "deno", "bun", "perl", "ruby", "php", "osascript", "open", "curl", "wget", "aws-vault", "saml2aws"}
var deniedExecEnv = []string{"PATH", "HOME", "BASH_ENV", "ENV", "ZDOTDIR", "NODE_OPTIONS", "AWS_CONFIG_FILE", "AWS_SHARED_CREDENTIALS_FILE", "CLOUDSDK_CONFIG", "AZURE_CONFIG_DIR"}
var deniedExecEnvPrefixes = []string{"DYLD_", "LD_", "PYTHON", "CLOUDSDK_PYTHON"}
var extraExecPlugins struct {
	sync.RWMutex
	names []string
}

func hasString(items []string, want string) bool {
	for _, item := range items {
		if item == want {
			return true
		}
	}
	return false
}
func RefusedExtraPlugins(names []string) []string {
	out := []string{}
	for _, name := range names {
		name = strings.TrimSpace(name)
		if strings.Contains(name, "/") || hasString(neverExtra, name) {
			out = append(out, name)
		}
	}
	return out
}
func SetExtraPlugins(names []string) []string {
	refused := RefusedExtraPlugins(names)
	kept := []string{}
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name != "" && !hasString(refused, name) {
			kept = append(kept, name)
		}
	}
	extraExecPlugins.Lock()
	extraExecPlugins.names = kept
	extraExecPlugins.Unlock()
	return refused
}
func execKind(name string) (string, []string) {
	if hasString(allowedExecPlugins, name) {
		return "any", nil
	}
	extraExecPlugins.RLock()
	extra := hasString(extraExecPlugins.names, name)
	extraExecPlugins.RUnlock()
	if extra {
		return "any", nil
	}
	if hasString(allowedExecWrappers, name) {
		return "wrapper", nil
	}
	for _, entry := range allowedExecSubcommands {
		if entry.name == name {
			return "sub:" + strings.Join(entry.args, " "), entry.args
		}
	}
	return "", nil
}
func pluginAllowList() string {
	out := append([]string{}, allowedExecPlugins...)
	extraExecPlugins.RLock()
	out = append(out, extraExecPlugins.names...)
	extraExecPlugins.RUnlock()
	for _, entry := range allowedExecSubcommands {
		out = append(out, entry.name+" "+strings.Join(entry.args, " "))
	}
	for _, name := range allowedExecWrappers {
		out = append(out, name+" exec … -- <an allowed plugin>")
	}
	return strings.Join(out, ", ")
}
func CheckExecCommand(command string) error { return CheckExecInvocation(command, nil) }
func CheckExecInvocation(command string, args []string) error {
	cmd := strings.TrimSpace(command)
	if cmd == "" {
		return errors.New("exec credential plugin has no command")
	}
	refuse := func(why string) error {
		return fmt.Errorf("exec credential plugin '%s' is not allowed (%s) — Otto only runs %s", cmd, why, pluginAllowList())
	}
	if strings.Contains(cmd, "/") && !strings.HasPrefix(cmd, "/") {
		return refuse("a relative path")
	}
	base := cmd
	if strings.Contains(cmd, "/") {
		base = filepath.Base(cmd)
	}
	kind, sub := execKind(base)
	if kind == "" {
		return refuse("not an allowed plugin")
	}
	if strings.Contains(cmd, "/") {
		if real, e := filepath.EvalSymlinks(cmd); e == nil {
			resolvedKind, _ := execKind(filepath.Base(real))
			if resolvedKind != kind {
				return refuse("it resolves to '" + real + "'")
			}
		}
	}
	given := make([]string, len(args))
	for i, arg := range args {
		given[i] = strings.TrimSpace(arg)
	}
	if kind == "any" {
		return nil
	}
	if kind != "wrapper" {
		if len(given) >= len(sub) {
			match := true
			for i, arg := range sub {
				if given[i] != arg {
					match = false
					break
				}
			}
			if match {
				return nil
			}
		}
		return refuse(fmt.Sprintf("'%s' only runs as '%s %s'", base, base, strings.Join(sub, " ")))
	}
	separator := -1
	for i, arg := range given {
		if arg == "--" {
			separator = i
			break
		}
	}
	if len(given) == 0 || given[0] != "exec" || separator < 0 || separator+1 >= len(given) {
		return refuse(fmt.Sprintf("'%s' only runs as '%s exec … -- <an allowed plugin>'", base, base))
	}
	inner := given[separator+1]
	if hasString(allowedExecWrappers, filepath.Base(inner)) {
		return refuse("a wrapper inside a wrapper")
	}
	return CheckExecInvocation(inner, given[separator+2:])
}
func object(v any) map[string]any { m, _ := v.(map[string]any); return m }
func array(v any) []any           { a, _ := v.([]any); return a }
func str(v any) string            { s, _ := v.(string); return s }
func CheckExecBlock(exec any) error {
	m := object(exec)
	command := str(m["command"])
	args := []string{}
	for _, arg := range array(m["args"]) {
		args = append(args, str(arg))
	}
	if e := CheckExecInvocation(command, args); e != nil {
		return e
	}
	for _, entry := range array(m["env"]) {
		name := strings.TrimSpace(str(object(entry)["name"]))
		upper := asciiUpper(name)
		denied := hasString(deniedExecEnv, upper)
		for _, prefix := range deniedExecEnvPrefixes {
			if strings.HasPrefix(upper, prefix) {
				denied = true
			}
		}
		if denied {
			return fmt.Errorf("exec credential plugin '%s' may not set %s — it would let the plugin load foreign code or configuration", strings.TrimSpace(command), name)
		}
	}
	return nil
}
func CheckAuthProvider(ap any) error {
	m := object(ap)
	name, ok := m["name"].(string)
	if !ok {
		name = "?"
	}
	config := object(m["config"])
	if strings.TrimSpace(str(config["cmd-path"])) != "" || strings.TrimSpace(str(config["cmd-args"])) != "" {
		return fmt.Errorf("legacy auth-provider '%s' runs a command (cmd-path) — Otto refuses it; use an exec credential plugin (%s) instead", name, pluginAllowList())
	}
	return nil
}
func CheckKubeconfigUser(name string, user any) error {
	m := object(user)
	if block, ok := m["exec"]; ok && block != nil {
		if e := CheckExecBlock(block); e != nil {
			return fmt.Errorf("kubeconfig user '%s': %s", name, e)
		}
	}
	if block, ok := m["auth-provider"]; ok && block != nil {
		if e := CheckAuthProvider(block); e != nil {
			return fmt.Errorf("kubeconfig user '%s': %s", name, e)
		}
	}
	return nil
}
func CheckKubeconfig(cfg any, context *string) error {
	m := object(cfg)
	users := array(m["users"])
	var wanted *string
	if context != nil {
		for _, entry := range array(m["contexts"]) {
			c := object(entry)
			if name, ok := c["name"].(string); ok && name == *context {
				if user, ok := object(c["context"])["user"].(string); ok {
					wanted = &user
				}
				break
			}
		}
	}
	selected := users
	if wanted != nil {
		var found []any
		for _, u := range users {
			if str(object(u)["name"]) == *wanted {
				found = append(found, u)
			}
		}
		if len(found) > 0 {
			selected = found
		}
	}
	for _, entry := range selected {
		u := object(entry)
		if user, ok := u["user"]; ok {
			if e := CheckKubeconfigUser(str(u["name"]), user); e != nil {
				return e
			}
		}
	}
	return nil
}

// ParseKubeconfigYAML separates YAML parsing from plugin policy so AWS can keep
// its source-specific generated-file error categories while sharing this policy.
func ParseKubeconfigYAML(text string) (any, error) {
	var value any
	if e := yaml.UnmarshalWithOptions([]byte(text), &value, yaml.UseJSONUnmarshaler()); e != nil {
		return nil, e
	}
	return value, nil
}
func CheckKubeconfigYAML(text string, context *string) error {
	cfg, e := ParseKubeconfigYAML(text)
	if e != nil {
		return core.Error{Kind: core.Invalid, Detail: "kubeconfig is not valid YAML: " + e.Error()}
	}
	if e = CheckKubeconfig(cfg, context); e != nil {
		return core.Error{Kind: core.Invalid, Detail: e.Error()}
	}
	return nil
}

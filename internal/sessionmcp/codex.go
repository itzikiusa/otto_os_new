package sessionmcp

import (
	"fmt"
	"strings"
)

func tomlString(s string) string {
	return `"` + strings.ReplaceAll(strings.ReplaceAll(s, `\`, `\\`), `"`, `\"`) + `"`
}
func overrides(key, command string, args []string, timeout int) []string {
	quoted := make([]string, len(args))
	for i, a := range args {
		quoted[i] = tomlString(a)
	}
	return []string{"-c", "mcp_servers." + key + ".command=" + tomlString(command), "-c", "mcp_servers." + key + ".args=[" + strings.Join(quoted, ",") + "]", "-c", fmt.Sprintf("mcp_servers.%s.tool_timeout_sec=%d", key, timeout)}
}
func CodexMCPInjectArgs(ottod, creds string) []string {
	return overrides(OttoServer, ottod, []string{"mcp-tools", "--config", creds}, ClientToolTimeoutSeconds)
}
func (l *Launchers) CodexBrowserArgs() []string {
	p, a := l.BrowserCommand()
	return overrides(BrowserServer, p, a, ClientToolTimeoutSeconds)
}

type CodexUserServers struct{ Args, Delivered []string }

func bareKey(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}
func codexKey(s string) (string, bool) {
	var b strings.Builder
	alpha := false
	for _, c := range strings.TrimSpace(s) {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' {
			alpha = true
			b.WriteRune(c)
		} else if c == '_' || c == '-' {
			b.WriteRune(c)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String(), alpha
}
func (l *Launchers) CodexUserServerArgs(users []ServerSpec, envFile func(ServerSpec) (string, error)) CodexUserServers {
	out := CodexUserServers{Args: []string{}, Delivered: []string{}}
	used := map[string]bool{OttoServer: true, BrowserServer: true}
	for _, s := range users {
		if bareKey(s.Name) {
			used[s.Name] = true
		}
	}
	for _, s := range users {
		if reserved(s.Name) {
			continue
		}
		key := s.Name
		if !bareKey(key) {
			k, ok := codexKey(key)
			if !ok || used[k] {
				continue
			}
			key = k
			used[k] = true
		}
		p, a := s.Command, s.Args
		if len(s.Env) > 0 {
			if !validEnv(s.Env) {
				continue
			}
			path, e := envFile(s)
			if e != nil {
				continue
			}
			p = "/bin/sh"
			a = append([]string{"-c", EnvExecScript, path, s.Command}, s.Args...)
		}
		out.Args = append(out.Args, overrides(key, p, a, UserServerToolTimeoutSeconds)...)
		out.Delivered = append(out.Delivered, s.Name)
	}
	return out
}

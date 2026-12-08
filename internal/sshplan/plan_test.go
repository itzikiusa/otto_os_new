package sshplan

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"otto/internal/connectionsrepo"
)

func str(s string) *string { return &s }
func config() TunnelConfig {
	return TunnelConfig{Host: "bastion.example.com", Port: 2222, User: "fixture-user", IdentityFile: str("/outside/workspace/.ssh/id_rsa")}
}
func base() []string {
	return []string{"-N", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=accept-new", "-o", "ExitOnForwardFailure=yes", "-o", "ConnectTimeout=10", "-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=2", "-o", "LogLevel=DEBUG1", "-o", "ControlMaster=no", "-o", "ControlPath=none", "-p", "2222", "-i", "/outside/workspace/.ssh/id_rsa"}
}
func TestLocalForwardArgsShapeAndIPv6(t *testing.T) {
	for _, tc := range []struct{ host, want string }{{"db.internal", "db.internal"}, {"fd00::5", "[fd00::5]"}, {"[fd00::5]", "[fd00::5]"}, {"10.0.0.5", "10.0.0.5"}} {
		got, e := LocalForwardArgs(config(), 54321, tc.host, 3306)
		want := append(base(), "-L", "127.0.0.1:54321:"+tc.want+":3306", "--", "fixture-user@bastion.example.com")
		if e != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("%s args %v: %v", tc.host, got, e)
		}
	}
}
func TestSOCKSForwardArgsShapeAndIdentity(t *testing.T) {
	got, e := SOCKSForwardArgs(config(), 1080)
	want := append(base(), "-D", "127.0.0.1:1080", "--", "fixture-user@bastion.example.com")
	if e != nil || !reflect.DeepEqual(got, want) {
		t.Fatal(got, e)
	}
	c := config()
	c.IdentityFile = nil
	c.User = ""
	got, e = SOCKSForwardArgs(c, 1080)
	if e != nil || strings.Contains(strings.Join(got, " "), " -i ") || got[len(got)-1] != "bastion.example.com" {
		t.Fatal(got, e)
	}
	c.IdentityFile = str("")
	got, e = SOCKSForwardArgs(c, 0)
	if e != nil || strings.Contains(strings.Join(got, " "), " -i ") {
		t.Fatal(got, e)
	}
}
func TestTunnelHostAndUserValidation(t *testing.T) {
	for _, host := range []string{"10.0.0.5", "bastion-1.internal", "fe80::1", "[fe80::1]", "a_b", ".", "host."} {
		c := config()
		c.Host = host
		if e := c.Validate(); e != nil {
			t.Fatal(host, e)
		}
	}
	for _, host := range []string{"", "-oFoo=bar", "host name", "a;b", "a\nb", "[not-ip]", "fe80::1%en0", strings.Repeat("a", 254)} {
		c := config()
		c.Host = host
		if e := c.Validate(); e == nil {
			t.Fatal("invalid host accepted", host)
		}
		if _, e := LocalForwardArgs(c, 1, "h", 2); e == nil {
			t.Fatal("planner failed to validate")
		}
	}
	for _, user := range []string{"", "fixture-user", "user;literal"} {
		c := config()
		c.User = user
		if e := c.Validate(); e != nil {
			t.Fatal(user, e)
		}
	}
	for _, user := range []string{"-oFoo=bar", "a b", "a\nb", "a\u0085b", "a\x00b"} {
		c := config()
		c.User = user
		if e := c.Validate(); e == nil {
			t.Fatal("invalid user accepted")
		}
	}
}
func TestTunnelConfigDefaultsAndShape(t *testing.T) {
	c, e := ParseTunnelConfig(json.RawMessage(`{"host":"h"}`))
	if e != nil || c.Port != 22 || c.User != "" || c.IdentityFile != nil {
		t.Fatal(c, e)
	}
	for _, raw := range []string{`{}`, `{"host":"h","port":null}`, `{"host":"h","port":"22"}`, `{"host":"h","port":65536}`, `{"host":"h","user":null}`, `{"host":null}`} {
		if _, e := ParseTunnelConfig(json.RawMessage(raw)); e == nil {
			t.Fatal("bad config accepted", raw)
		}
	}
	c, e = ParseTunnelConfig(json.RawMessage(`{"host":"h","port":0,"identity_file":"~/.ssh/key"}`))
	if e != nil || c.Port != 0 || *c.IdentityFile != "~/.ssh/key" {
		t.Fatal(c, e)
	}
	for _, raw := range []string{`{}`, `{"ssh":null}`, `[]`, `true`, `42`} {
		v, e := NestedTunnelConfig(json.RawMessage(raw))
		if e != nil || v != nil {
			t.Fatal(v, e)
		}
	}
	if _, e := NestedTunnelConfig(json.RawMessage(`{"ssh":{"host":"-option"}}`)); e == nil {
		t.Fatal("nested validation missing")
	}
}
func TestSSHFullTerminalCommand(t *testing.T) {
	spec, e := BuildSSHCommand(json.RawMessage(`{"host":"db.example.com","port":2222,"user":"deploy","identity_file":"/outside/workspace/.ssh/id_ed25519","jump":"bastion.example.com"}`), TerminalOptions{})
	want := []string{"-o", "StrictHostKeyChecking=accept-new", "-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=2", "-i", "/outside/workspace/.ssh/id_ed25519", "-p", "2222", "-J", "bastion.example.com", "--", "deploy@db.example.com"}
	if e != nil || spec.Program != "ssh" || !reflect.DeepEqual(spec.Args, want) || len(spec.Env) != 0 || spec.Cwd != nil {
		t.Fatal(spec, e)
	}
}
func TestSSHMinimalMissingHostAndOptionChecks(t *testing.T) {
	s, e := BuildSSHCommand(json.RawMessage(`{"host":"h1"}`), TerminalOptions{})
	if e != nil || !reflect.DeepEqual(s.Args, []string{"-o", "StrictHostKeyChecking=accept-new", "-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=2", "--", "h1"}) {
		t.Fatal(s, e)
	}
	for _, raw := range []string{`{"user":"me"}`, `{"host":""}`, `{"host":3}`, `{"host":null}`} {
		s, e = BuildSSHCommand(json.RawMessage(raw), TerminalOptions{Shell: "/outside/workspace/bin/zsh"})
		if e != nil || s.Program != "/outside/workspace/bin/zsh" || !reflect.DeepEqual(s.Args, []string{"-l"}) {
			t.Fatal(s, e)
		}
	}
	s, e = BuildSSHCommand(json.RawMessage(`{}`), TerminalOptions{})
	if e != nil || s.Program != "bash" {
		t.Fatal(s, e)
	}
	for _, raw := range []string{`{"host":"-oProxyCommand=x"}`, `{"host":"h1","user":"-oProxyCommand=x"}`, `{"host":"h1","jump":"-oProxyCommand=x"}`, `{"host":"h 1"}`, `{"host":"h\u0000x"}`} {
		if _, e := BuildSSHCommand(json.RawMessage(raw), TerminalOptions{}); e == nil {
			t.Fatal("unsafe terminal params accepted", raw)
		}
	}
	// The source terminal builder is deliberately more permissive than tunnels.
	if _, e := BuildSSHCommand(json.RawMessage(`{"host":"a;b","user":"u;literal","identity_file":"-literal-file"}`), TerminalOptions{}); e != nil {
		t.Fatal("tightened source behavior", e)
	}
}
func TestSSHPortShapes(t *testing.T) {
	for _, tc := range []struct {
		port string
		want []string
	}{{`"+22"`, []string{"-p", "22"}}, {`"00022"`, []string{"-p", "22"}}, {`0`, []string{"-p", "0"}}, {`65535`, []string{"-p", "65535"}}, {`""`, nil}, {`null`, nil}} {
		s, e := BuildSSHCommand(json.RawMessage(`{"host":"h","port":`+tc.port+`}`), TerminalOptions{})
		if e != nil {
			t.Fatal(tc.port, e)
		}
		got := strings.Join(s.Args, " ")
		if tc.want == nil {
			if strings.Contains(got, " -p ") {
				t.Fatal(got)
			}
		} else if !strings.Contains(got, strings.Join(tc.want, " ")) {
			t.Fatal(got)
		}
	}
	for _, port := range []string{`-1`, `65536`, `22.0`, `true`, `" 22"`, `"-1"`, `"22 "`, `"+"`} {
		_, e := BuildSSHCommand(json.RawMessage(`{"host":"h","port":`+port+`}`), TerminalOptions{})
		if e == nil || e.Error() != "invalid: ssh: param 'port' must be a port number" {
			t.Fatal(port, e)
		}
	}
}
func TestKeepaliveDefersToUserSSHConfig(t *testing.T) {
	if got := KeepaliveOptions(str("ſerverAliveInterval 60")); len(got) != 4 {
		t.Fatal("source uses ASCII case folding", got)
	}
	for _, tc := range []struct {
		config *string
		want   []string
	}{{nil, []string{"-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=2"}}, {str("Host *\n  serveraliveinterval 60\n"), []string{"-o", "ServerAliveCountMax=2"}}, {str("ServerAliveInterval=0\nHost x\n\tServerAliveCountMax 9\n"), []string{}}, {str("# ServerAliveInterval 5\nServerAliveIntervalX 1\n"), []string{"-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=2"}}} {
		if got := KeepaliveOptions(tc.config); !reflect.DeepEqual(got, tc.want) {
			t.Fatal(got)
		}
	}
}
func TestIdentityPathAndPermissions(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want *string
	}{{`{"identity_file":" /outside/key ","ssh":{"identity_file":"nested"}}`, str("/outside/key")}, {`{"ssh":{"identity_file":"~/.ssh/key"}}`, str("~/.ssh/key")}, {`{"identity_file":"","ssh":{"identity_file":"nested"}}`, nil}, {`{"identity_file":null,"ssh":{"identity_file":"nested"}}`, str("nested")}} {
		got := SSHKeyPath(json.RawMessage(tc.raw))
		if !reflect.DeepEqual(got, tc.want) {
			t.Fatal(got, tc.want)
		}
	}
	for _, mode := range []uint32{0600, 0400, 0100600} {
		if KeyPermWarning("/k", mode) != nil {
			t.Fatal(mode)
		}
	}
	for _, bit := range []uint32{0040, 0020, 0010, 0004, 0002, 0001} {
		w := KeyPermWarning("/outside/key", 0600|bit)
		if w == nil || !strings.Contains(*w, "chmod 600 /outside/key") {
			t.Fatal(bit, w)
		}
	}
	w := KeyPermWarning("/k", 0100644)
	if w == nil || !strings.Contains(*w, "0o644") || strings.Contains(*w, "0o100644") {
		t.Fatal(w)
	}
}

type secrets struct {
	calls []string
	value *string
	err   error
}

func (s *secrets) Get(_ context.Context, key string) (*string, error) {
	s.calls = append(s.calls, key)
	return s.value, s.err
}
func TestOptionalSecretResolutionAndSavedPlan(t *testing.T) {
	s := &secrets{value: str("fixture-password")}
	c := connectionsrepo.Connection{Kind: connectionsrepo.SSH, Params: json.RawMessage(`{"host":"h"}`)}
	v, e := FetchSecret(context.Background(), c, s)
	if e != nil || v != nil || len(s.calls) != 0 {
		t.Fatal("unexpected secret access")
	}
	c.SecretRef = str("opaque-fixture-reference")
	spec, e := PlanSavedSSH(context.Background(), c, s, TerminalOptions{})
	if e != nil || len(s.calls) != 1 || s.calls[0] != *c.SecretRef || strings.Contains(strings.Join(spec.Args, " "), "fixture-password") || len(spec.Env) != 0 {
		t.Fatal(spec, e)
	}
	s.err = errors.New("fixture keychain failure")
	if _, e = PlanSavedSSH(context.Background(), c, s, TerminalOptions{}); !errors.Is(e, s.err) {
		t.Fatal("secret error not propagated", e)
	}
	s.err = nil
	s.value = nil
	if _, e = PlanSavedSSH(context.Background(), c, s, TerminalOptions{}); e != nil {
		t.Fatal("missing optional secret must not block SSH", e)
	}
}
func TestForwardReadyLineMatchesOnlyThisPort(t *testing.T) {
	line := "debug1: Local forwarding listening on 127.0.0.1 port 54321."
	if !IsForwardReadyLine(line, 54321) || IsForwardReadyLine(line, 5432) || IsForwardReadyLine("debug1: Local connections to 127.0.0.1:54321 forwarded to remote address db:3306", 54321) {
		t.Fatal("readiness mismatch")
	}
}

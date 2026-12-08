// Package sshplan builds source-compatible SSH terminal and tunnel commands.
// It does not spawn processes, dial hosts, inspect private keys or read Keychain.
package sshplan

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
	"unicode"

	"otto/internal/core"
)

type TunnelConfig struct {
	Host         string  `json:"host"`
	Port         uint16  `json:"port"`
	User         string  `json:"user"`
	IdentityFile *string `json:"identity_file"`
	ProxyJump    *string `json:"proxy_jump,omitempty"`
}

func ParseTunnelConfig(data json.RawMessage) (TunnelConfig, error) {
	var c TunnelConfig
	e := json.Unmarshal(data, &c)
	return c, e
}
func (c *TunnelConfig) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if e := json.Unmarshal(data, &fields); e != nil {
		return e
	}
	host, ok := fields["host"]
	if !ok {
		return fmt.Errorf("missing field 'host'")
	}
	if string(host) == "null" {
		return fmt.Errorf("invalid null host")
	}
	for _, k := range []string{"port", "user"} {
		if string(fields[k]) == "null" {
			return fmt.Errorf("invalid null %s", k)
		}
	}
	type plain TunnelConfig
	v := plain{Port: 22}
	if e := json.Unmarshal(data, &v); e != nil {
		return e
	}
	*c = TunnelConfig(v)
	return nil
}
func validIPv6(host string) bool {
	ip, e := netip.ParseAddr(host)
	return e == nil && ip.Is6() && ip.Zone() == ""
}
func ValidSSHHost(host string) bool {
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		return validIPv6(host[1 : len(host)-1])
	}
	if validIPv6(host) {
		return true
	}
	if len(host) == 0 || len(host) > 253 || strings.HasPrefix(host, "-") {
		return false
	}
	for i := 0; i < len(host); i++ {
		b := host[i]
		if !(b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '.' || b == '-' || b == '_') {
			return false
		}
	}
	return true
}
func ValidSSHUser(user string) bool {
	if strings.HasPrefix(user, "-") {
		return false
	}
	for _, c := range user {
		if unicode.IsSpace(c) || unicode.IsControl(c) {
			return false
		}
	}
	return true
}

// ValidProxyJump matches otto-ssh valid_proxy_jump: one or more comma-separated
// [user@]host[:port] hops, none empty, none starting with '-', no whitespace or controls.
func ValidProxyJump(jump string) bool {
	if jump == "" {
		return false
	}
	for _, r := range jump {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return false
		}
	}
	for _, hop := range strings.Split(jump, ",") {
		if hop == "" || strings.HasPrefix(hop, "-") {
			return false
		}
	}
	return true
}
func validIdentityFile(path string) bool {
	if path == "" {
		return false
	}
	for _, r := range path {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}
func (c TunnelConfig) jump() string {
	if c.ProxyJump == nil {
		return ""
	}
	if strings.TrimSpace(*c.ProxyJump) == "" {
		return ""
	}
	return *c.ProxyJump
}
func (c TunnelConfig) Validate() error {
	if !ValidSSHHost(c.Host) {
		return core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("ssh tunnel host '%s' is not a valid hostname or IP address", c.Host)}
	}
	if !ValidSSHUser(c.User) {
		return core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("ssh tunnel user '%s' is not a valid user name", c.User)}
	}
	if c.IdentityFile != nil && *c.IdentityFile != "" && !validIdentityFile(*c.IdentityFile) {
		return core.Error{Kind: core.Invalid, Detail: "ssh identity_file must not contain control characters or newlines"}
	}
	if jump := c.jump(); jump != "" && !ValidProxyJump(jump) {
		return core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("ssh tunnel jump host '%s' must be [user@]host[:port] hops separated by commas, with no spaces and none starting with '-'", jump)}
	}
	return nil
}
func baseArgs(c TunnelConfig) []string {
	a := []string{"-N", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=accept-new", "-o", "ExitOnForwardFailure=yes", "-o", "ConnectTimeout=10", "-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=2", "-o", "LogLevel=DEBUG1", "-o", "ControlMaster=no", "-o", "ControlPath=none", "-p", strconv.Itoa(int(c.Port))}
	if c.IdentityFile != nil && *c.IdentityFile != "" {
		a = append(a, "-i", *c.IdentityFile)
	}
	if jump := c.jump(); jump != "" {
		a = append(a, "-J", jump)
	}
	return a
}
func target(c TunnelConfig) string {
	if c.User == "" {
		return c.Host
	}
	return c.User + "@" + c.Host
}
func forwardHost(host string) string {
	if validIPv6(host) {
		return "[" + host + "]"
	}
	return host
}

// LocalForwardArgs includes the validation performed by SshTunnel::open before
// its private local_forward_args builder. No local port is reserved here.
func LocalForwardArgs(c TunnelConfig, localPort uint16, remoteHost string, remotePort uint16) ([]string, error) {
	if e := c.Validate(); e != nil {
		return nil, e
	}
	a := baseArgs(c)
	return append(a, "-L", fmt.Sprintf("127.0.0.1:%d:%s:%d", localPort, forwardHost(remoteHost), remotePort), "--", target(c)), nil
}
func SOCKSForwardArgs(c TunnelConfig, localPort uint16) ([]string, error) {
	if e := c.Validate(); e != nil {
		return nil, e
	}
	a := baseArgs(c)
	return append(a, "-D", fmt.Sprintf("127.0.0.1:%d", localPort), "--", target(c)), nil
}
func IsForwardReadyLine(line string, port uint16) bool {
	return strings.Contains(line, fmt.Sprintf("Local forwarding listening on 127.0.0.1 port %d.", port))
}
func NestedTunnelConfig(params json.RawMessage) (*TunnelConfig, error) {
	var p map[string]json.RawMessage
	if e := json.Unmarshal(params, &p); e != nil {
		var v any
		if e = json.Unmarshal(params, &v); e != nil {
			return nil, core.Error{Kind: core.Invalid, Detail: "invalid ssh config: " + e.Error()}
		}
		return nil, nil
	}
	raw, ok := p["ssh"]
	if !ok || string(raw) == "null" {
		return nil, nil
	}
	c, e := ParseTunnelConfig(raw)
	if e != nil {
		return nil, core.Error{Kind: core.Invalid, Detail: "invalid ssh config: " + e.Error()}
	}
	if e = c.Validate(); e != nil {
		return nil, e
	}
	return &c, nil
}

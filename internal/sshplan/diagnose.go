package sshplan

import "strings"

// Pattern order and literal hints mirror otto-ssh/diagnose.rs.
var sshPatterns = [][2]string{
	{"remote host identification has changed", "the server's host key changed since it was first trusted. If that is expected (rebuilt server), remove the old key with `ssh-keygen -R <host>` and test again; otherwise do not connect"},
	{"host key verification failed", "the server's host key does not match ~/.ssh/known_hosts. If the server was rebuilt, run `ssh-keygen -R <host>` and test again"},
	{"unprotected private key file", "the identity file is readable by other users, so ssh ignores it. Fix: chmod 600 <identity file>"},
	{"bad permissions", "the identity file is readable by other users, so ssh ignores it. Fix: chmod 600 <identity file>"},
	{"no such identity", "the identity file does not exist — check the path (a leading ~ is expanded)"},
	{"too many authentication failures", "ssh offered too many keys before the right one. Set the identity file explicitly on this connection"},
	{"permission denied (", "the server rejected the login. Check the user name and the identity file, or load the key into ssh-agent (`ssh-add`). Password-only logins work only in a terminal session"},
	{"could not resolve hostname", "the host name doesn't resolve. Check the spelling, or connect the VPN / DNS that knows it"},
	{"nodename nor servname", "the host name doesn't resolve. Check the spelling, or connect the VPN / DNS that knows it"},
	{"connection refused", "nothing is listening on that port. Check the port, and that sshd runs on the host"},
	{"no route to host", "the host is unreachable from this Mac. Check the VPN, firewall or security group"},
	{"network is unreachable", "this Mac has no route to that network. Check Wi-Fi / VPN"},
	{"timed out", "the host didn't answer. Check the VPN, firewall / security group, the port, or the jump host"},
	{"administratively prohibited", "the SSH server refuses port forwarding (AllowTcpForwarding no) — ask its admin, or use a different bastion"},
	{"address already in use", "a local port Otto picked was taken by another process — try again"},
	{"kex_exchange_identification", "the server closed the connection before login — often a firewall, fail2ban or MaxStartups limit. Wait a moment and retry"},
	{"connection closed by", "the server closed the connection — often a firewall, fail2ban, or a jump host that can't reach the target"},
	{"connection reset by", "the connection was reset — often a firewall or VPN dropping it. Retry, and check the jump host"},
}

// DiagnoseSSH preserves the source ordered failure classes for CLI and tunnel callers.
func DiagnoseSSH(stderr string) (string, *string) {
	lines := []string{}
	for _, line := range strings.Split(stderr, "\n") {
		line = strings.TrimSpace(line)
		l := strings.ToLower(line)
		noise := strings.HasPrefix(l, "warning: permanently added") || strings.HasPrefix(l, "pseudo-terminal will not be allocated") || strings.HasPrefix(l, "**") || (strings.HasPrefix(l, "connection to ") && strings.HasSuffix(l, " closed.")) || strings.HasPrefix(l, "sftp>") || strings.HasPrefix(l, "debug")
		if line != "" && !noise {
			lines = append(lines, line)
		}
	}
	for _, pattern := range sshPatterns {
		for _, line := range lines {
			if strings.Contains(strings.ToLower(line), pattern[0]) {
				hint := pattern[1]
				return line, &hint
			}
		}
	}
	if len(lines) > 0 {
		return lines[len(lines)-1], nil
	}
	return "", nil
}

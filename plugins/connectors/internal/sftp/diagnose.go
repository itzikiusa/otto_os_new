package sftp

import (
	"bytes"
	"strings"
)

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

const diagnosticLimit = 64 * 1024

type sshDiagnosis struct {
	line string
	rank int
}

func (d *sshDiagnosis) consider(raw string) {
	line := strings.TrimSpace(raw)
	lower := strings.ToLower(line)
	noise := strings.HasPrefix(lower, "warning: permanently added") ||
		strings.HasPrefix(lower, "pseudo-terminal will not be allocated") ||
		strings.HasPrefix(lower, "**") ||
		(strings.HasPrefix(lower, "connection to ") && strings.HasSuffix(lower, " closed.")) ||
		strings.HasPrefix(lower, "sftp>") || strings.HasPrefix(lower, "debug")
	if line == "" || noise {
		return
	}
	for rank, pattern := range sshPatterns {
		if strings.Contains(lower, pattern[0]) {
			if d.line == "" || rank < d.rank {
				d.line, d.rank = line, rank
			}
			return
		}
	}
	if d.line == "" || d.rank == len(sshPatterns) {
		d.line, d.rank = line, len(sshPatterns)
	}
}

// diagnoseSSH keeps the first line of the highest-priority SSH failure class
// and otherwise the last explanatory line.
func diagnoseSSH(stderr string) (string, *string) {
	var diagnostic sshDiagnosis
	for line := range strings.SplitSeq(stderr, "\n") {
		diagnostic.consider(line)
	}
	if diagnostic.line != "" && diagnostic.rank < len(sshPatterns) {
		hint := sshPatterns[diagnostic.rank][1]
		return diagnostic.line, &hint
	}
	return diagnostic.line, nil
}

// diagnosticBuffer drains ordinary stderr so it cannot block an in-flight
// mutation. Only one bounded partial line and the selected diagnosis are kept.
type diagnosticBuffer struct {
	partial    []byte
	diagnostic sshDiagnosis
}

func (b *diagnosticBuffer) Write(p []byte) (int, error) {
	for data := p; len(data) != 0; {
		line, rest, complete := bytes.Cut(data, []byte{'\n'})
		if len(b.partial) == 0 && complete {
			b.consider(line[:min(len(line), diagnosticLimit)])
		} else {
			b.partial = append(b.partial, line[:min(len(line), diagnosticLimit-len(b.partial))]...)
			if complete {
				b.consider(b.partial)
				b.partial = b.partial[:0]
			}
		}
		data = rest
	}
	return len(p), nil
}

func (b *diagnosticBuffer) consider(line []byte) {
	// Most verbose output is discarded already. Skip converting complete debug
	// lines to strings before the common diagnostic filter.
	line = bytes.TrimSpace(line)
	if len(line) >= len("debug") && bytes.EqualFold(line[:len("debug")], []byte("debug")) {
		return
	}
	b.diagnostic.consider(lossyUTF8(line))
}

func (b *diagnosticBuffer) Bytes() []byte {
	if len(b.partial) != 0 {
		b.consider(b.partial)
	}
	return []byte(b.diagnostic.line)
}

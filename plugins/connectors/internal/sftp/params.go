package sftp

import (
	"fmt"
	"net/netip"
	"strconv"
	"strings"
	"unicode"

	"github.com/itzikiusa/otto-plugin-connectors/internal/core"
)

func (p Params) validate() error {
	invalid := func(detail string) error { return core.Error{Kind: core.Invalid, Detail: detail} }
	if !validHost(p.Host) {
		return invalid(fmt.Sprintf("sftp host '%s' is not a valid hostname or IP address", p.Host))
	}
	if p.User != nil && (strings.HasPrefix(*p.User, "-") || containsSpaceOrControl(*p.User)) {
		return invalid(fmt.Sprintf("sftp user '%s' is not a valid user name", *p.User))
	}
	if p.IdentityFile != nil && strings.ContainsFunc(*p.IdentityFile, unicode.IsControl) {
		return invalid("sftp identity_file must not contain control characters or newlines")
	}
	if p.Jump != nil && strings.TrimSpace(*p.Jump) != "" {
		if !validJump(*p.Jump) {
			return invalid(fmt.Sprintf("sftp jump host '%s' must be [user@]host[:port] hops separated by commas, with no spaces and none starting with '-'", *p.Jump))
		}
	}
	return nil
}

func validHost(host string) bool {
	address := host
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		address = host[1 : len(host)-1]
	}
	if ip, err := netip.ParseAddr(address); err == nil && ip.Is6() && ip.Zone() == "" {
		return true
	}
	if host == "" || len(host) > 253 || host[0] == '-' {
		return false
	}
	for i := range len(host) {
		c := host[i]
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '.' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

func containsSpaceOrControl(text string) bool {
	return strings.ContainsFunc(text, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) })
}

func validJump(jump string) bool {
	if containsSpaceOrControl(jump) {
		return false
	}
	for _, hop := range strings.Split(jump, ",") {
		if hop == "" || hop[0] == '-' {
			return false
		}
	}
	return true
}

// A single jump with an explicit identity uses that key on both hops. Quote
// shell arguments after escaping OpenSSH token expansions in their values.
func jumpArgs(jump string, identity *string) []string {
	if identity == nil || *identity == "" || strings.Contains(jump, ",") {
		return []string{"-J", jump}
	}
	quote := func(value string) string {
		return "'" + strings.NewReplacer("%", "%%", "'", `'\''`).Replace(value) + "'"
	}
	target := jump
	command := "ssh -i " + quote(*identity) + " -o IdentitiesOnly=yes -o BatchMode=yes -o StrictHostKeyChecking=accept-new -o ConnectTimeout=10 -o GSSAPIAuthentication=no -o ControlMaster=no -o ControlPath=none"
	if colon := strings.LastIndexByte(jump, ':'); colon >= 0 {
		host, port := jump[:colon], jump[colon+1:]
		if _, err := strconv.ParseUint(port, 10, 16); err == nil && (strings.HasSuffix(host, "]") || !strings.Contains(host, ":")) {
			target = host
			command += " -p " + port
		}
	}
	target = strings.NewReplacer("[", "", "]", "").Replace(target)
	return []string{"-o", "ProxyCommand=" + command + " -W %h:%p -- " + quote(target)}
}

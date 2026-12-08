package sshplan

import (
	"encoding/json"
	"fmt"
	"strings"
)

// SSHKeyPath preserves the source's direct.or(nested) order BEFORE trimming.
// In particular an explicitly empty direct path suppresses a nested path.
func SSHKeyPath(params json.RawMessage) *string {
	var p map[string]json.RawMessage
	if e := json.Unmarshal(params, &p); e != nil {
		return nil
	}
	readString := func(raw json.RawMessage) *string {
		if len(raw) == 0 || string(raw) == "null" {
			return nil
		}
		var s string
		if e := json.Unmarshal(raw, &s); e != nil {
			return nil
		}
		return &s
	}
	path := readString(p["identity_file"])
	if path == nil {
		var nested map[string]json.RawMessage
		if e := json.Unmarshal(p["ssh"], &nested); e == nil {
			path = readString(nested["identity_file"])
		}
	}
	if path == nil {
		return nil
	}
	s := strings.TrimSpace(*path)
	if s == "" {
		return nil
	}
	return &s
}

// KeyPermWarning is advisory; it never blocks access or changes a key file.
// Mode is the Unix metadata mode, and paths are reported exactly as entered.
func KeyPermWarning(path string, mode uint32) *string {
	perms := mode & 0777
	if perms&0077 == 0 {
		return nil
	}
	s := fmt.Sprintf("SSH key file '%s' has insecure permissions (0o%o) — readable by group/other. OpenSSH may refuse it. Fix: chmod 600 %s", path, perms, path)
	return &s
}

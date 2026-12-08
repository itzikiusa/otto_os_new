// Package promptguard contains source approval detection and bounded raw-byte
// rolling scans. Runtime input authority belongs to the actual session manager.
package promptguard

import "strings"

type approval struct {
	needles []string
	keys    string
}

var continuation = approval{[]string{"press enter to continue", "press any key to continue", "press enter to retry"}, "\r"}

func approvalsFor(provider string) []approval {
	var rules []approval
	switch provider {
	case "shell":
		return nil
	case "claude":
		rules = []approval{{[]string{"do you trust the files in this folder"}, "1\r"}, continuation}
	case "codex":
		rules = []approval{{[]string{"do you trust the files in this folder", "allow codex to work in this folder", "trust this directory"}, "\r"}, continuation}
	case "agy":
		rules = []approval{{[]string{"do you trust the files in this folder", "trust this folder", "allow access to this folder", "grant access to this directory"}, "\r"}, continuation}
	default:
		rules = []approval{{[]string{"do you trust the files in this folder", "trust the authors of this folder", "trust this folder", "trust this directory", "allow access to this folder", "grant access to this directory", "allow these servers to start"}, "y\r"}, continuation}
	}
	return rules
}

func DetectApproval(provider, screen string) []byte {
	for _, r := range approvalsFor(provider) {
		for _, needle := range r.needles {
			if strings.Contains(screen, needle) {
				return []byte(r.keys)
			}
		}
	}
	return nil
}

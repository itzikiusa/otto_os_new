//go:build (darwin || linux) && cgo

package orchestrator

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
)

// This exact-request corpus is available only in the reexecuted test binary.
// Unknown requests fail; it is never a runtime substitute for an agent.
func sourceE2EFixtureReply(prompt, path string) (string, error) {
	file, e := os.Open(path)
	if e != nil {
		return "", e
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		var entry struct{ Prompt, Reply string }
		if e = json.Unmarshal(scanner.Bytes(), &entry); e != nil {
			return "", e
		}
		if entry.Prompt == prompt {
			return entry.Reply, nil
		}
	}
	if e = scanner.Err(); e != nil {
		return "", e
	}
	return "", fmt.Errorf("unprovisioned private source fixture request")
}

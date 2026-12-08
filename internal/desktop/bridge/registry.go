package bridge

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
)

// WindowRegistry is the windows_registry projection of the native window
// lifecycle. It does not read legacy/user state or invent a default window.
// The future lifecycle owner must seed it after loading its isolated registry
// and replace it after successful creates/closes. Until seeded it is unavailable.
type WindowRegistry struct {
	mu     sync.RWMutex
	ready  bool
	labels []string
}

func NewWindowRegistry() *WindowRegistry { return &WindowRegistry{} }
func registryLabel(label string) bool {
	if label == "main" {
		return true
	}
	n, ok := strings.CutPrefix(label, "w")
	if !ok || n == "" {
		return false
	}
	for _, r := range n {
		if r < '0' || r > '9' {
			return false
		}
	}
	number, err := strconv.ParseUint(n, 10, 32)
	return err == nil && number >= 2
}
func (r *WindowRegistry) Replace(labels []string) error {
	seen := map[string]bool{}
	for _, label := range labels {
		if !registryLabel(label) || seen[label] {
			return fmt.Errorf("invalid native registry window label")
		}
		seen[label] = true
	}
	copyLabels := append([]string{}, labels...)
	r.mu.Lock()
	r.labels = copyLabels
	r.ready = true
	r.mu.Unlock()
	return nil
}
func (r *WindowRegistry) WindowsRegistry(ctx context.Context) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if !r.ready {
		return nil, ErrUnavailable
	}
	return append([]string{}, r.labels...), nil
}

package vault

import (
	"os"
	"otto/internal/core"
	"path/filepath"
)

func componentPrefix(path, root string) bool {
	rel, e := filepath.Rel(root, path)
	return e == nil && rel != ".." && (len(rel) < 3 || rel[:3] != "../")
}
func (e *Engine) refuseProtected(root, path string) error {
	set := e.policy()
	if set.InProtectedDir(root) {
		if set.IsDeniedFile(path) {
			return core.Error{Kind: core.Forbidden, Detail: "path holds credentials or Otto's own state"}
		}
		return nil
	}
	if set.IsDeniedFile(path) || set.InProtectedDir(path) {
		return core.Error{Kind: core.Forbidden, Detail: "path holds credentials or Otto's own state"}
	}
	if p := set.ContainedIn(path); p != nil {
		return core.Error{Kind: core.Forbidden, Detail: "path contains " + *p + ", which holds credentials or Otto's own state"}
	}
	return nil
}
func (e *Engine) absGuarded(root, rel string) (string, error) {
	rootc, err := canonical(root)
	if err != nil {
		return "", core.Error{Kind: core.Conflict, Detail: "vault root missing: " + err.Error()}
	}
	target := joinPath(rootc, rel)
	existing := filepath.Dir(target)
	for {
		if _, err = os.Stat(existing); err == nil || existing == rootc {
			break
		}
		parent := filepath.Dir(existing)
		if parent == existing {
			existing = rootc
			break
		}
		existing = parent
	}
	if pc, err := canonical(existing); err == nil && !componentPrefix(pc, rootc) {
		return "", core.Error{Kind: core.Forbidden, Detail: "path escapes the vault"}
	}
	if err = e.refuseProtected(rootc, target); err != nil {
		return "", err
	}
	return target, nil
}
func (e *Engine) absConfined(root, rel string) (string, error) {
	rootc, err := canonical(root)
	if err != nil {
		return "", core.Error{Kind: core.Conflict, Detail: "vault root missing: " + err.Error()}
	}
	resolved, err := canonical(joinPath(rootc, rel))
	if err != nil {
		return "", core.Error{Kind: core.NotFound, Detail: rel}
	}
	if !componentPrefix(resolved, rootc) {
		return "", core.Error{Kind: core.Forbidden, Detail: "path escapes the vault"}
	}
	if err = e.refuseProtected(rootc, resolved); err != nil {
		return "", err
	}
	return resolved, nil
}

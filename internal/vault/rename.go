package vault

import (
	"context"
	"os"
	"otto/internal/core"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"
)

type renameReply struct {
	result RenameResult
	err    error
}

// Rename owns the complete mutation once admitted. A disconnected request may
// stop waiting, but cannot leave a move half-published or abandon backlinks.
func (e *Engine) Rename(ctx context.Context, ws string, id int64, from, to string) (RenameResult, error) {
	done, err := e.admit()
	if err != nil {
		return RenameResult{}, err
	}
	answer := make(chan renameReply, 1)
	go func() {
		defer done()
		result, err := e.renameToCompletion(context.WithoutCancel(ctx), ws, id, from, to)
		answer <- renameReply{result, err}
	}()
	select {
	case result := <-answer:
		return result.result, result.err
	case <-ctx.Done():
		return RenameResult{}, ctx.Err()
	}
}
func (e *Engine) renameToCompletion(ctx context.Context, ws string, id int64, from, to string) (RenameResult, error) {
	var out RenameResult
	v, err := e.getScoped(ctx, ws, id)
	if err != nil {
		return out, err
	}
	unlock, err := takeGate(ctx, e.writeLock(v.RootPath))
	if err != nil {
		return out, err
	}
	defer unlock()
	fromRel, err := checkRel(from)
	if err != nil {
		return out, err
	}
	toRel, err := checkRel(to)
	if err != nil {
		return out, err
	}
	if fromRel == toRel {
		return out, core.Error{Kind: core.Invalid, Detail: "from and to are the same path"}
	}
	s := e.indexState(id)
	if err = s.ensure(ctx, e.store, id); err != nil {
		return out, err
	}
	release, err := s.lockPublication(ctx)
	if err != nil {
		return out, err
	}
	defer func() {
		if release != nil {
			release()
		}
	}()
	s.mutated([]string{fromRel, toRel})
	root := v.RootPath
	fromAbs, err := e.absGuarded(root, fromRel)
	if err != nil {
		return out, err
	}
	toAbs, err := e.absGuarded(root, toRel)
	if err != nil {
		return out, err
	}
	source, err := os.Stat(fromAbs)
	if err != nil {
		return out, core.Error{Kind: core.NotFound, Detail: fromRel}
	}
	caseOnly := sourceLower(fromRel) == sourceLower(toRel)
	if target, err := os.Stat(toAbs); err == nil {
		source, err := os.Stat(fromAbs)
		if err != nil {
			return out, dbError("rename source identity", err)
		}
		a, ae := canonical(fromAbs)
		b, be := canonical(toAbs)
		sameEntry := os.SameFile(source, target) && (ae == nil && be == nil && a == b || ae != nil && be != nil)
		if !caseOnly || !sameEntry {
			return out, core.Error{Kind: core.Conflict, Detail: "target exists: " + toRel}
		}
	}
	moved := map[string]string{}
	if source.IsDir() {
		notes, err := e.store.AllNotes(ctx, id)
		if err != nil {
			return out, err
		}
		for _, n := range notes {
			if strings.HasPrefix(n.Path, fromRel+"/") {
				moved[n.Path] = toRel + "/" + strings.TrimPrefix(n.Path, fromRel+"/")
			}
		}
		files, err := e.store.AllFilePaths(ctx, id)
		if err != nil {
			return out, err
		}
		for _, p := range files {
			if strings.HasPrefix(p, fromRel+"/") {
				moved[p] = toRel + "/" + strings.TrimPrefix(p, fromRel+"/")
			}
		}
	} else {
		moved[fromRel] = toRel
	}
	affected := map[string]bool{}
	for old := range moved {
		sources, err := e.store.LinkingSources(ctx, id, old)
		if err != nil {
			return out, err
		}
		for _, src := range sources {
			affected[src] = true
		}
	}
	for old, next := range moved {
		if strings.HasSuffix(asciiLower(old), ".md") {
			delete(affected, old)
			affected[next] = true
		}
	}
	before := NewResolveIndex(nil)
	notes, err := e.store.AllNotes(ctx, id)
	if err != nil {
		return out, err
	}
	for _, n := range notes {
		before.Insert(n.Path)
	}
	files, err := e.store.AllFilePaths(ctx, id)
	if err != nil {
		return out, err
	}
	for _, p := range files {
		before.Insert(p)
	}
	reverse := map[string]string{}
	after := before.Clone()
	for old, next := range moved {
		reverse[next] = old
		after.Remove(old)
		after.Insert(next)
	}
	if err = os.MkdirAll(filepath.Dir(toAbs), 0755); err != nil {
		return out, dbError("mkdir", err)
	}
	if caseOnly {
		temp := filepath.Join(filepath.Dir(fromAbs), ".otto-rename-"+core.NewID())
		if err = moveExclusive(fromAbs, temp); err != nil {
			return out, err
		}
		if err = moveExclusive(temp, toAbs); err != nil {
			if rollback := moveExclusive(temp, fromAbs); rollback != nil {
				return out, core.Error{Kind: core.Internal, Detail: err.Error() + "; rollback failed: " + rollback.Error() + "; source retained at " + temp}
			}
			return out, err
		}
	} else {
		if err = moveExclusive(fromAbs, toAbs); err != nil {
			return out, err
		}
	}
	e.mu.Lock()
	hook := e.renameHook
	e.renameHook = nil
	e.mu.Unlock()
	if hook != nil {
		hook()
	}
	out = RenameResult{From: fromRel, To: toRel, LinksFailed: []string{}}
	for src := range affected {
		n, err := e.rewriteMovedLinks(s, root, src, moved, reverse, before, after)
		if err != nil {
			e.options.Logger.Warn("vault rename: link rewrite failed", "vault", id, "source", src, "error", err)
			out.LinksFailed = append(out.LinksFailed, src)
		} else {
			out.LinksUpdated += n
		}
	}
	sort.Strings(out.LinksFailed)
	release()
	release = nil
	e.rescanAfterMutation(ctx, id)
	return out, nil
}
func moveExclusive(from, to string) error {
	err := moveAbsoluteNoReplace(from, to)
	if err == nil {
		return nil
	}
	if os.IsExist(err) {
		return core.Error{Kind: core.Conflict, Detail: "target exists: " + to}
	}
	return dbError("rename", err)
}
func (e *Engine) rewriteMovedLinks(s *indexState, root, src string, moved, reverse map[string]string, before, after *ResolveIndex) (int64, error) {
	abs, err := e.absGuarded(root, src)
	if err != nil {
		return 0, err
	}
	raw, err := os.ReadFile(abs)
	if err != nil || !utf8.Valid(raw) {
		return 0, nil
	}
	content := string(raw)
	srcBefore := src
	if old, ok := reverse[src]; ok {
		srcBefore = old
	}
	var count int64
	rewritten := RewriteLinks(content, func(kind, raw string) *string {
		old := before.Resolve(srcBefore, raw)
		if old == nil {
			return nil
		}
		desired, wasMoved := moved[*old]
		if !wasMoved {
			desired = *old
		}
		if !wasMoved && srcBefore == src {
			return nil
		}
		if current := after.Resolve(src, raw); current != nil && *current == desired {
			return nil
		}
		dir := parentDir(src)
		styled := newRawFor(raw, kind, dir, desired)
		fixed := resolvingRaw(after, src, kind, styled, desired)
		if fixed == raw {
			return nil
		}
		count++
		return &fixed
	})
	if rewritten != content && count > 0 {
		revision, err := prepareRevision(root, src, raw, []byte(rewritten), "rename links", false)
		if err != nil {
			return 0, err
		}
		parent, name, err := textParent(root, src)
		if err != nil {
			return 0, err
		}
		defer closeFD(parent)
		s.mutated([]string{src})
		if err = atomicReplaceAt(parent, name, []byte(rewritten)); err != nil {
			return 0, err
		}
		if err = commitRevision(root, revision); err != nil {
			return 0, err
		}
		return count, nil
	}
	return 0, nil
}
func newRawFor(old, kind, srcDir, dst string) string {
	if kind == "md" {
		if strings.HasPrefix(old, "/") {
			return "/" + dst
		}
		return relativePath(srcDir, dst)
	}
	stripped := dst
	if !strings.HasSuffix(asciiLower(old), ".md") {
		stripped = strings.TrimSuffix(dst, ".md")
	}
	if strings.HasPrefix(old, "/") {
		return "/" + stripped
	}
	if strings.Contains(old, "/") {
		return stripped
	}
	return basename(stripped)
}
func resolvingRaw(ix *ResolveIndex, src, kind, styled, dst string) string {
	lands := func(raw string) bool { p := ix.Resolve(src, raw); return p != nil && *p == dst }
	if lands(styled) {
		return styled
	}
	full := dst
	if kind != "md" && !strings.HasSuffix(asciiLower(styled), ".md") {
		full = strings.TrimSuffix(dst, ".md")
	}
	if lands(full) {
		return full
	}
	if lands("/" + full) {
		return "/" + full
	}
	return styled
}
func relativePath(fromDir, to string) string {
	from := []string{}
	if fromDir != "" {
		from = strings.Split(fromDir, "/")
	}
	target := strings.Split(to, "/")
	common := 0
	for common < len(from) && common < len(target) && from[common] == target[common] {
		common++
	}
	out := []string{}
	for i := common; i < len(from); i++ {
		out = append(out, "..")
	}
	out = append(out, target[common:]...)
	return strings.Join(out, "/")
}

package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"otto/internal/contextengine"
	"otto/internal/spa"
)

const (
	// This pilot qualifies the exact released v1 inventory worker.
	skillsInventoryPin  = "05223c5031272e78ea433226a28e9d6752347b2b70cea64fcd9e393fae29bcc0"
	skillsInventoryWait = 150 * time.Millisecond
)

type skillInventoryReader func(context.Context, string) ([]contextengine.SkillFile, bool)

var errSkillsInventoryBusy = errors.New("installed Skills inventory worker is busy")

func installedSkillsInventory(life context.Context, packages *spa.FirstPartyPluginUI, tempRoot string) skillInventoryReader {
	if packages == nil {
		return nil
	}
	lookup := newInstalledSkillsInventory(life, packages.ResolveActive, tempRoot, skillsInventoryWait, callSelectedSavedPlanner)
	return func(ctx context.Context, root string) ([]contextengine.SkillFile, bool) {
		files, err := lookup(ctx, root)
		return files, err == nil
	}
}

// The ordinary route has a short fallback budget. The package qualification
// uses the transport's bounded deadline to observe the actual cold artifact.
func newInstalledSkillsInventory(
	life context.Context,
	resolve func(string) (*spa.VerifiedActivePluginUI, bool),
	tempRoot string,
	wait time.Duration,
	call func(context.Context, string, spa.VerifiedFirstPartyWorker, []byte) ([]byte, error),
) func(context.Context, string) ([]contextengine.SkillFile, error) {
	type result struct {
		rows []contextengine.SkillFile
		err  error
	}
	permit := make(chan struct{}, 1)
	return func(ctx context.Context, root string) ([]contextengine.SkillFile, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := life.Err(); err != nil {
			return nil, err
		}
		if !filepath.IsAbs(root) || len(root) > 4096 {
			return nil, errors.New("installed Skills inventory needs an absolute skill directory")
		}
		select {
		case permit <- struct{}{}:
		default:
			return nil, errSkillsInventoryBusy
		}

		ctx, cancel := context.WithTimeout(ctx, wait)
		defer cancel()
		stop := context.AfterFunc(life, cancel)
		defer stop()
		done := make(chan result, 1)
		go func() {
			var reply result
			defer func() {
				<-permit
				done <- reply
			}()
			before, err := os.Lstat(root)
			if err != nil || !before.IsDir() {
				reply.err = errors.New("installed Skills inventory directory is unavailable")
				return
			}
			installed, ok := resolve("skills-lab")
			if !ok || installed == nil || installed.Worker.SHA256 != skillsInventoryPin {
				reply.err = errors.New("installed Skills inventory package is not verified")
				return
			}
			if err := ctx.Err(); err != nil {
				reply.err = err
				return
			}
			frame, err := json.Marshal(map[string]any{"version": 1, "input": map[string]string{
				"operation": "file_inventory", "path": root,
			}})
			if err != nil {
				reply.err = err
				return
			}
			// The existing transport stages private verified executable bytes,
			// bounds stdout and joins the subprocess before releasing the permit.
			wire, err := call(ctx, tempRoot, installed.Worker, append(frame, '\n'))
			if err != nil {
				reply.err = err
				return
			}
			if err := ctx.Err(); err != nil {
				reply.err = err
				return
			}
			after, err := os.Lstat(root)
			if err != nil || !os.SameFile(before, after) {
				reply.err = errors.New("installed Skills inventory directory changed during lookup")
				return
			}
			reply.rows = qualifiedSkillsInventory(root, wire)
			if reply.rows == nil {
				reply.err = errors.New("installed Skills inventory reply did not qualify")
			}
		}()

		select {
		case reply := <-done:
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			return reply.rows, reply.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func qualifiedSkillsInventory(root string, frame []byte) []contextengine.SkillFile {
	var response struct {
		Version int                       `json:"version"`
		Output  []contextengine.SkillFile `json:"output"`
		Error   string                    `json:"error"`
	}
	if json.Unmarshal(frame, &response) != nil || response.Version != 1 || response.Error != "" || response.Output == nil {
		return nil
	}
	dir, err := os.OpenRoot(root)
	if err != nil {
		return nil
	}
	defer dir.Close()
	var previous string
	foundSkill := false
	for _, row := range response.Output {
		if row.Path <= previous || filepath.ToSlash(filepath.Clean(row.Path)) != row.Path ||
			!filepath.IsLocal(row.Path) || strings.ContainsAny(row.Path, "\\\uFFFD") {
			return nil
		}
		info, err := dir.Lstat(row.Path)
		if err != nil || !info.Mode().IsRegular() || uint64(info.Size()) != row.Size {
			return nil
		}
		previous = row.Path
		foundSkill = foundSkill || row.Path == "SKILL.md"
	}
	if !foundSkill {
		return nil
	}
	return response.Output
}

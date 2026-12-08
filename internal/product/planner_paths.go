package product

import (
	"otto/internal/swarmrepo"
	"otto/internal/transcript"
	"strings"
	"unicode/utf8"
)

// PlannerPaths separates source env::var home presence from the resolved home
// used to own the runtime. TempDir is the raw Rust standard OS temporary path;
// only conversion to a planner's String cwd is lossy.
type PlannerPaths struct {
	Home    *string
	TempDir string
}

func CapturePlannerPaths(lookup func(string) (string, bool), standardTemp string) PlannerPaths {
	out := PlannerPaths{TempDir: standardTemp}
	if lookup != nil {
		for _, key := range []string{"HOME", "USERPROFILE"} {
			if value, present := lookup(key); present && utf8.ValidString(value) {
				out.Home = &value
				break
			}
		}
	}
	return out
}
func clonePlannerPaths(paths *PlannerPaths) *PlannerPaths {
	if paths == nil {
		return nil
	}
	copy := *paths
	if paths.Home != nil {
		home := *paths.Home
		copy.Home = &home
	}
	return &copy
}
func (s *TaskSeeder) ExpandPath(path string) string {
	var home *string
	if s.options.PlannerPaths != nil {
		home = s.options.PlannerPaths.Home
	} else {
		home = &s.options.Home
	}
	if home == nil {
		return path
	}
	if path == "~" {
		return *home
	}
	if strings.HasPrefix(path, "~/") {
		return strings.TrimRight(*home, "/") + "/" + path[2:]
	}
	return path
}
func (s *TaskSeeder) PlannerCWD(project swarmrepo.SwarmProject) string {
	if project.RepoPath != nil {
		return s.ExpandPath(*project.RepoPath)
	}
	if s.options.PlannerPaths != nil {
		return transcript.LossyUTF8([]byte(s.options.PlannerPaths.TempDir))
	}
	return s.options.TempDir
}

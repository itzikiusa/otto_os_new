package browserlive

import (
	"os"
	"otto/internal/orderedjson"
	"otto/internal/transcript"
	"strings"
	"unicode"
)

const MaxDownloadBytes uint64 = 200 * 1024 * 1024
const GuardSlots = 64

// ProcessKey is comparable and can index the runtime's shared process map.
// Ephemeral ignores workspace/owner; persistent jars retain all three fields.
type ProcessKey struct {
	Ephemeral              bool
	Workspace, Owner, Name string
}

func ProcessKeyForProfile(workspace, owner, profile string) ProcessKey {
	if profile == EphemeralProfile {
		return ProcessKey{Ephemeral: true}
	}
	return ProcessKey{Workspace: workspace, Owner: owner, Name: profile}
}
func (k ProcessKey) UserDataDir(dataDir string) string {
	base := transcript.JoinPath(dataDir, "browser")
	if k.Ephemeral {
		return transcript.JoinPath(base, "ephemeral-udd")
	}
	return transcript.JoinPath(base, "profiles", SafeSegment(k.Workspace), SafeSegment(k.Owner), SafeSegment(k.Name))
}
func (k ProcessKey) DownloadsDir(dataDir string) string {
	base := transcript.JoinPath(dataDir, "browser", "downloads")
	if k.Ephemeral {
		return transcript.JoinPath(base, "ephemeral", "_default")
	}
	return transcript.JoinPath(base, SafeSegment(k.Workspace), SafeSegment(k.Owner), SafeSegment(k.Name))
}
func (k ProcessKey) LogName() string {
	if k.Ephemeral {
		return "chrome-ephemeral.log"
	}
	return "chrome-" + SafeSegment(k.Workspace) + "-" + SafeSegment(k.Owner) + "-" + SafeSegment(k.Name) + ".log"
}
func EphemeralDownloadsDir(dataDir, workspace, owner string) string {
	return transcript.JoinPath(dataDir, "browser", "downloads", "ephemeral", SafeSegment(workspace), SafeSegment(owner))
}

// RestrictDir is best-effort, as in the source: owner-only browser state.
func RestrictDir(dir string) { _ = os.Chmod(dir, 0700) }
func DownloadBehavior(policy DownloadPolicy, dir string, contextID *string) *orderedjson.Object {
	o := orderedjson.New()
	if policy == DownloadBlock {
		o.Set("behavior", "deny")
		o.Set("eventsEnabled", true)
	} else {
		_ = os.MkdirAll(dir, 0777)
		RestrictDir(dir)
		o.Set("behavior", "allowAndName")
		o.Set("downloadPath", dir)
		o.Set("eventsEnabled", true)
	}
	if contextID != nil {
		o.Set("browserContextId", *contextID)
	}
	return o
}
func IsWebURL(raw string) bool {
	return strings.HasPrefix(raw, "http://") || strings.HasPrefix(raw, "https://")
}
func SanitizeFilename(raw string) string {
	var b strings.Builder
	n := 0
	for _, r := range raw {
		if unicode.IsControl(r) {
			continue
		}
		if n == 200 {
			break
		}
		if r == '/' || r == '\\' || r == ':' {
			r = '_'
		}
		b.WriteRune(r)
		n++
	}
	s := strings.TrimLeft(strings.TrimSpace(b.String()), ".")
	if s == "" {
		return "download"
	}
	return s
}

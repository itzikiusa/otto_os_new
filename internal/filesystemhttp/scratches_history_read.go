package filesystemhttp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/secretpaths"
)

const scratchHistorySearchBytes = 32 << 20

type scratchHistoryListResponse struct {
	Entries []scratchHistoryRecord `json:"entries"`
}

type scratchHistoryEntryResponse struct {
	Entry          scratchHistoryRecord `json:"entry"`
	Content        string               `json:"content"`
	CurrentContent *string              `json:"current_content"`
	CurrentExists  bool                 `json:"current_exists"`
}

type scratchHistoryQuery struct {
	root, path, search, id string
	includeDeleted        bool
	limit                 int
}

func parseScratchHistoryQuery(values url.Values, list bool) (scratchHistoryQuery, string) {
	q := scratchHistoryQuery{includeDeleted: true, limit: 100}
	fields := []string{"root", "id"}
	if list {
		fields = []string{"root", "path", "q", "include_deleted", "limit"}
	}
	for _, field := range fields {
		if len(values[field]) > 1 {
			return q, "duplicate field `" + field + "`"
		}
	}
	if !values.Has("root") {
		return q, "missing field `root`"
	}
	q.root = values.Get("root")
	if !list {
		if !values.Has("id") {
			return q, "missing field `id`"
		}
		q.id = values.Get("id")
		return q, ""
	}
	q.path, q.search = values.Get("path"), strings.ToLower(strings.TrimSpace(values.Get("q")))
	if values.Has("include_deleted") {
		switch values.Get("include_deleted") {
		case "true":
		case "false":
			q.includeDeleted = false
		default:
			return q, "include_deleted must be true or false"
		}
	}
	if values.Has("limit") {
		n, err := strconv.ParseUint(values.Get("limit"), 10, strconv.IntSize)
		if err != nil {
			return q, "invalid limit"
		}
		q.limit = max(1, int(min(n, 500)))
	}
	return q, ""
}

func (h *handler) serveScratchHistory(w http.ResponseWriter, r *http.Request, actor auth.Context, list bool) {
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		queryError(w, r, "invalid query")
		return
	}
	q, invalidQuery := parseScratchHistoryQuery(values, list)
	if invalidQuery != "" {
		queryError(w, r, invalidQuery)
		return
	}
	if strings.TrimSpace(q.root) == "" {
		problem(w, r, invalid("missing 'root' parameter"))
		return
	}
	resp, err := filesystemWork(r.Context(), readPool, 10*time.Second, func(ctx context.Context) (any, error) {
		project, err := h.openIDEProject(ctx, actor.EffectiveUser, q.root, false)
		if err != nil {
			return nil, err
		}
		defer project.dir.Close()
		checkScratchAccess := h.o.Scratches.rootAccess(actor.EffectiveUser)
		bucket := h.o.Scratches.openHistoryBucket(project.path)
		if bucket != nil {
			defer bucket.Close()
		}
		if list {
			return h.listScratchHistory(ctx, actor.EffectiveUser, project, checkScratchAccess, bucket, q)
		}
		return h.getScratchHistoryEntry(ctx, actor.EffectiveUser, project, checkScratchAccess, bucket, q.id)
	})
	if err != nil {
		problem(w, r, err)
		return
	}
	respond(w, r, http.StatusOK, resp)
}

func (s *Scratches) openHistoryBucket(project string) *os.Root {
	history, err := os.OpenRoot(filepath.Join(s.dataDir, "ide-local-history"))
	if err != nil {
		return nil
	}
	defer history.Close()
	name := scratchHistoryBucket(project)
	info, err := history.Lstat(name)
	if err != nil || !info.IsDir() {
		return nil
	}
	bucket, err := history.OpenRoot(name)
	if err != nil {
		return nil
	}
	current, err := bucket.Stat(".")
	if err != nil || !os.SameFile(info, current) {
		bucket.Close()
		return nil
	}
	return bucket
}

func loadScratchHistoryRecords(bucket *os.Root) []scratchHistoryRecord {
	if bucket == nil {
		return nil
	}
	info, err := bucket.Lstat("index.json")
	if err != nil {
		return nil
	}
	raw, ok := scratchSnapshot(bucket, "index.json", info)
	var index scratchHistoryIndex
	if !ok || json.Unmarshal(raw, &index) != nil {
		return nil
	}
	rows := make([]scratchHistoryRecord, 0, len(index.Entries))
	for _, rawEntry := range index.Entries {
		var e scratchHistoryRecord
		if json.Unmarshal(rawEntry, &e) != nil {
			return nil
		}
		rows = append(rows, e)
	}
	return rows
}

// A deleted file still has a canonical prospective path. Authorize both that
// path and the stored path, including Scratches nested inside a workspace root.
func historyPathAllowed(user identity.User, project rootedIDEProject, scratchAccess func(string) (bool, bool), path string) (string, error) {
	path = filepath.Clean(path)
	resolved, ok := historyCanonicalPath(path)
	if !ok || !filepath.IsAbs(path) || !within(path, project.path) || !within(resolved, project.path) {
		return "", forbidden("local history entry path escapes workspace root")
	}
	for _, candidate := range []string{path, resolved} {
		if _, allowed := scratchAccess(candidate); !allowed {
			return "", forbidden("Scratches belong to their owner")
		}
		if historyProtectedPath(user, project, candidate) {
			return "", forbidden("local history entry targets a protected secret path")
		}
	}
	return resolved, nil
}

func historyCanonicalPath(path string) (string, bool) {
	if resolved, err := canonicalIDE(path); err == nil {
		return resolved, true
	}
	if prospective := secretpaths.CanonicalizeProspective(path); prospective != nil {
		return *prospective, true
	}
	return path, false
}

func historyProtectedPath(user identity.User, project rootedIDEProject, path string) bool {
	return project.protected.IsDeniedDir(path) || project.protected.IsDeniedFile(path) ||
		(!user.IsRoot && project.protected.InProtectedDir(path))
}

func (h *handler) listScratchHistory(ctx context.Context, user identity.User, project rootedIDEProject, scratchAccess func(string) (bool, bool), bucket *os.Root, q scratchHistoryQuery) (scratchHistoryListResponse, error) {
	result := scratchHistoryListResponse{Entries: make([]scratchHistoryRecord, 0)}
	filter := q.path
	if filter != "" && filter != "." {
		var err error
		filter, err = h.ideLocalPath(filter)
		if err != nil {
			return result, err
		}
		if !filepath.IsAbs(filter) {
			filter = filepath.Join(project.path, filter)
		}
		filter, _ = historyCanonicalPath(filepath.Clean(filter))
		if !user.IsRoot && historyProtectedPath(user, project, filter) {
			return result, forbidden("local history filter targets a protected path")
		}
		if !within(filter, project.path) && !within(project.path, filter) {
			return result, nil
		}
	} else {
		filter = project.path
	}
	rows := loadScratchHistoryRecords(bucket)
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].Timestamp == rows[j].Timestamp {
			return rows[i].Seq > rows[j].Seq
		}
		return rows[i].Timestamp > rows[j].Timestamp
	})
	scanned := 0
	for _, row := range rows {
		if err := checkCancel(ctx); err != nil {
			return result, err
		}
		if len(result.Entries) >= q.limit {
			break
		}
		if (!q.includeDeleted && row.Event == "deleted") || !within(row.Path, filter) {
			continue
		}
		if _, err := historyPathAllowed(user, project, scratchAccess, row.Path); err != nil {
			continue
		}
		if q.search != "" && !historyTextContains(row.Label, q.search) && !historyTextContains(row.Relative, q.search) {
			if scanned >= scratchHistorySearchBytes {
				break
			}
			data, ok := readScratchHistoryBlob(bucket, row.Digest)
			if !ok {
				continue
			}
			scanned += len(data)
			if !historyTextContains(string(data), q.search) {
				continue
			}
		}
		row.Seq = 0
		result.Entries = append(result.Entries, row)
	}
	return result, nil
}

func historyTextContains(text, needleLower string) bool {
	// The predecessor uses ASCII-only case folding for an ASCII needle.
	for i := 0; i < len(needleLower); i++ {
		if needleLower[i] >= 0x80 {
			return strings.Contains(strings.ToLower(text), needleLower)
		}
	}
	for start := 0; start+len(needleLower) <= len(text); start++ {
		match := true
		for i := 0; i < len(needleLower); i++ {
			c := text[start+i]
			if c >= 'A' && c <= 'Z' {
				c += 'a' - 'A'
			}
			if c != needleLower[i] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

func readScratchHistoryBlob(bucket *os.Root, digest string) ([]byte, bool) {
	decoded, err := hex.DecodeString(digest)
	if bucket == nil || err != nil || len(decoded) != sha256.Size {
		return nil, false
	}
	name := filepath.Join("blobs", digest+".blob")
	info, err := bucket.Lstat(name)
	if err != nil {
		return nil, false
	}
	return scratchSnapshot(bucket, name, info)
}

func (h *handler) getScratchHistoryEntry(ctx context.Context, user identity.User, project rootedIDEProject, scratchAccess func(string) (bool, bool), bucket *os.Root, id string) (scratchHistoryEntryResponse, error) {
	for _, row := range loadScratchHistoryRecords(bucket) {
		if row.ID != id {
			continue
		}
		diskPath, err := historyPathAllowed(user, project, scratchAccess, row.Path)
		if err != nil {
			return scratchHistoryEntryResponse{}, err
		}
		data, ok := readScratchHistoryBlob(bucket, row.Digest)
		if !ok {
			return scratchHistoryEntryResponse{}, core.Error{Kind: core.NotFound, Detail: "local history blob for entry '" + id + "' was pruned or missing"}
		}
		row.Seq = 0
		result := scratchHistoryEntryResponse{Entry: row, Content: string(data)}
		cur, err := h.resolveIDEFile(ctx, user, project.path, diskPath, false)
		if err == nil {
			defer cur.dir.Close()
			if historyProtectedPath(user, project, cur.path) {
				return scratchHistoryEntryResponse{}, forbidden("local history entry targets a protected secret path")
			}
			info, err := cur.dir.Lstat(cur.name)
			result.CurrentExists = err == nil && info.Mode().IsRegular()
			if result.CurrentExists {
				if current, ok := scratchSnapshot(cur.dir, cur.name, info); ok {
					text := string(current)
					result.CurrentContent = &text
				}
			}
		}
		return result, nil
	}
	return scratchHistoryEntryResponse{}, core.Error{Kind: core.NotFound, Detail: "local history entry '" + id + "' not found"}
}

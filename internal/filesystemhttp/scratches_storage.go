package filesystemhttp

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"

	"otto/internal/core"
	"otto/internal/fsio"
	"otto/internal/secretpaths"
)

type archivedScratch struct {
	id, name, language, folder string
	content                    []byte
	mime                       sql.NullString
}

// Export each live archived document once. The gate is per owner; unrelated
// accounts can continue to open their own folder.
func (s *Scratches) export(ctx context.Context, owner string, root *os.Root) error {
	lock, err := s.exports.Lock(ctx, owner)
	if err != nil {
		return checkCancel(ctx)
	}
	defer lock.Close()
	rows, err := s.store.Reader.QueryContext(ctx, `
		SELECT d.id, d.name, d.language, d.folder, b.content, a.mime, a.data
		FROM workbench_docs d JOIN workbench_blobs b ON b.hash = d.content_hash
		LEFT JOIN workbench_assets a
		  ON d.language = 'image' AND a.id = TRIM(b.content) AND a.owner_id = d.owner_id
		WHERE d.owner_id = ? AND d.deleted_at IS NULL AND d.exported_path IS NULL
		ORDER BY d.created_at, d.id`, owner)
	if err != nil {
		return scratchInternal("list unexported workbench docs", err)
	}
	defer rows.Close()
	var docs []archivedScratch
	for rows.Next() {
		var doc archivedScratch
		var text string
		var data []byte
		if err = rows.Scan(&doc.id, &doc.name, &doc.language, &doc.folder, &text, &doc.mime, &data); err != nil {
			return scratchInternal("read unexported workbench doc", err)
		}
		if doc.language == "image" {
			if data == nil {
				continue
			}
			doc.content = data
		} else {
			doc.content = []byte(text)
		}
		docs = append(docs, doc)
	}
	if err = rows.Err(); err != nil {
		return scratchInternal("list unexported workbench docs", err)
	}
	if err = rows.Close(); err != nil {
		return scratchInternal("close workbench export rows", err)
	}
	for _, doc := range docs {
		rel, err := exportScratchDoc(ctx, root, doc)
		if err != nil {
			return err
		}
		// Once the file exists, complete its marker even if the caller left.
		if _, err = s.store.Writer.ExecContext(context.WithoutCancel(ctx),
			"UPDATE workbench_docs SET exported_path=? WHERE id=? AND owner_id=? AND exported_path IS NULL",
			filepath.ToSlash(rel), doc.id, owner); err != nil {
			return scratchInternal("mark workbench doc exported", err)
		}
	}
	return nil
}

func exportScratchDoc(ctx context.Context, root *os.Root, doc archivedScratch) (string, error) {
	var folders []string
	for _, part := range strings.Split(doc.folder, "/") {
		if name := scratchArchiveSegment(part); name != "" {
			folders = append(folders, name)
		}
	}
	dir := filepath.Join(folders...)
	if dir == "" {
		dir = "."
	}
	if err := root.MkdirAll(dir, 0777); err != nil {
		return "", scratchInternal("create export folder", err)
	}
	stem, ext := scratchArchiveName(doc)
	parent, err := root.OpenRoot(dir)
	if err != nil {
		return "", scratchInternal("open export folder", err)
	}
	defer parent.Close()
	tmp, _, err := prepareScratchBytes(parent, doc.content, 0666)
	if err != nil {
		return "", scratchInternal("write export", err)
	}
	defer parent.Remove(tmp)
	for n := 1; n < 1000; n++ {
		name := stem
		if n > 1 {
			name = fmt.Sprintf("%s (%d)", stem, n)
		}
		if ext != "" {
			name += "." + ext
		}
		if err := checkCancel(ctx); err != nil {
			return "", err
		}
		err = parent.Link(tmp, name)
		if err == nil {
			return filepath.Join(dir, name), nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return "", scratchInternal("publish Workbench export", err)
		}
	}
	return "", core.Error{Kind: core.Internal, Detail: "no free file name for " + stem}
}

func scratchArchiveSegment(raw string) string {
	var value strings.Builder
	for i, ch := range []rune(strings.TrimSpace(raw)) {
		if i == 120 {
			break
		}
		if unicode.IsControl(ch) || ch == '/' || ch == '\\' || ch == ':' {
			ch = '-'
		}
		value.WriteRune(ch)
	}
	return strings.TrimSpace(strings.TrimLeft(value.String(), "."))
}

func scratchArchiveName(doc archivedScratch) (string, string) {
	name := scratchArchiveSegment(doc.name)
	if name == "" {
		name = "untitled"
	}
	if dot := strings.LastIndexByte(name, '.'); dot > 0 {
		ext := name[dot+1:]
		if len(ext) >= 1 && len(ext) <= 8 && strings.IndexFunc(ext, func(r rune) bool {
			return !(r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z')
		}) < 0 {
			return name[:dot], ext
		}
	}
	if doc.mime.Valid {
		switch doc.mime.String {
		case "image/jpeg":
			return name, "jpg"
		case "image/gif":
			return name, "gif"
		case "image/webp":
			return name, "webp"
		case "image/svg+xml":
			return name, "svg"
		default:
			return name, "png"
		}
	}
	switch doc.language {
	case "mermaid":
		return name, "mmd"
	case "txt", "md", "json", "yaml", "toml", "csv", "tsv", "sql", "html", "xml", "svg",
		"css", "js", "ts", "py", "sh", "go", "rs", "java", "d2", "http", "diff":
		return name, doc.language
	default:
		return name, scratchSniff(doc.content)
	}
}

func scratchSniff(bytes []byte) string {
	text := strings.TrimSpace(strings.TrimLeft(strings.ToValidUTF8(string(bytes), "�"), "\uFEFF"))
	first, _, _ := strings.Cut(text, "\n")
	first = strings.TrimSpace(first)
	if strings.HasPrefix(first, "#!") {
		switch {
		case strings.Contains(first, "python"):
			return "py"
		case strings.Contains(first, "node"):
			return "js"
		default:
			return "sh"
		}
	}
	if (strings.HasPrefix(text, "{") || strings.HasPrefix(text, "[")) && json.Valid([]byte(text)) {
		return "json"
	}
	if strings.HasPrefix(text, "<") {
		lower := asciiLower(text)
		switch {
		case strings.Contains(lower, "<svg"):
			return "svg"
		case strings.HasPrefix(lower, "<!doctype html"), strings.Contains(lower, "<html"), strings.Contains(lower, "<div"):
			return "html"
		default:
			return "xml"
		}
	}
	if strings.HasPrefix(asciiLower(first), "curl ") {
		return "http"
	}
	word := first
	if at := strings.IndexFunc(word, func(r rune) bool {
		return !(r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z')
	}); at >= 0 {
		word = word[:at]
	}
	switch strings.ToUpper(word) {
	case "SELECT", "INSERT", "UPDATE", "DELETE", "WITH", "CREATE", "ALTER", "DROP", "TRUNCATE",
		"EXPLAIN", "SHOW", "DESCRIBE", "REPLACE", "MERGE", "GRANT", "USE":
		return "sql"
	}
	if strings.HasPrefix(first, "# ") || strings.HasPrefix(first, "## ") || strings.HasPrefix(first, "```") {
		return "md"
	}
	return "txt"
}

func prepareScratchBytes(dir *os.Root, data []byte, mode fs.FileMode) (string, fs.FileInfo, error) {
	name := ".otto-scratch-" + core.NewID()
	f, err := dir.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return "", nil, err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	var info fs.FileInfo
	if err == nil {
		info, err = f.Stat()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = dir.Remove(name)
	}
	return name, info, err
}

func (s *Scratches) write(ctx context.Context, path string, root *os.Root, rel, content string, protected *secretpaths.ProtectedSet) (any, error) {
	full := filepath.Join(path, rel)
	lock, err := ideWrites.Lock(ctx, full)
	if err != nil {
		return nil, checkCancel(ctx)
	}
	defer lock.Close()
	dir := filepath.Dir(rel)
	if err = root.MkdirAll(dir, 0777); err != nil {
		return nil, scratchInternal("create folder", err)
	}
	parent, err := root.OpenRoot(dir)
	if err != nil {
		return nil, scratchInternal("open folder", err)
	}
	defer parent.Close()
	leaf := filepath.Base(rel)
	before, err := parent.Lstat(leaf)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, scratchInternal("stat", err)
	}
	created := errors.Is(err, fs.ErrNotExist)
	if !created && !before.Mode().IsRegular() {
		return nil, invalid("scratch target is not a regular file")
	}
	old, oldOK := scratchSnapshot(parent, leaf, before)
	tmp, info, err := prepareScratchBytes(parent, []byte(content), 0666)
	if err != nil {
		return nil, scratchInternal("write", err)
	}
	defer parent.Remove(tmp)
	if err = checkCancel(ctx); err != nil {
		return nil, err
	}
	if created {
		err = parent.Link(tmp, leaf)
	} else {
		now, checkErr := parent.Lstat(leaf)
		if checkErr != nil || !fsio.SameFileVersion(before, now) {
			return nil, ideSaveConflict(full)
		}
		err = parent.Rename(tmp, leaf)
	}
	if errors.Is(err, fs.ErrExist) {
		return nil, ideSaveConflict(full)
	}
	if err != nil {
		return nil, scratchInternal("write", err)
	}
	if oldOK {
		s.recordHistory(protected, path, full, old, "saved", "Before agent write", true, 14)
	}
	s.recordHistory(protected, path, full, []byte(content), "saved", "Agent write", true, 14)
	return struct {
		scratchMeta
		Created bool `json:"created"`
	}{newScratchMeta(rel, info), created}, nil
}

const maxScratchHistoryFile = 2 << 20

func scratchSnapshot(root *os.Root, file string, before fs.FileInfo) ([]byte, bool) {
	if before == nil || !before.Mode().IsRegular() || before.Size() > maxScratchHistoryFile {
		return nil, false
	}
	f, err := root.OpenFile(file, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !fsio.SameFileVersion(before, info) {
		return nil, false
	}
	data, err := io.ReadAll(io.LimitReader(f, maxScratchHistoryFile+1))
	return data, err == nil && scratchSnapshotText(data)
}

func scratchSnapshotText(data []byte) bool {
	return len(data) <= maxScratchHistoryFile && bytes.IndexByte(data, 0) < 0 && utf8.Valid(data)
}

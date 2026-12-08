package assistant

import (
	"context"
	"encoding/base64"
	"errors"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/sys/unix"
	"otto/internal/assistantdocs"
	"otto/internal/assistantrepo"
	"otto/internal/core"
	"otto/internal/transcript"
)

const MaxAttachmentBytes = 20 * 1024 * 1024
const AttachmentBodyLimit = 30 * 1024 * 1024
const InboxOrphanGrace = 24 * time.Hour
const InboxSweepEvery = time.Hour

type Attachments struct{ threads *Threads }
type AttachmentReq struct {
	Name          string  `json:"name"`
	MIME          *string `json:"mime"`
	ContentBase64 string  `json:"content_base64"`
}

func NewAttachments(threads *Threads) (*Attachments, error) {
	if threads == nil {
		return nil, errors.New("assistant attachments: actual shared threads required")
	}
	return &Attachments{threads}, nil
}
func (a *Attachments) Inbox(owner string) string {
	return transcript.JoinPath(assistantdocs.AssistantDir(a.threads.o.DataDir, owner), "inbox")
}
func plainComponent(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, "/\\\x00")
}
func SafeAttachmentName(raw string) *string {
	n := strings.TrimSpace(raw)
	// Rust rsplit retains an empty final segment, unlike FieldsFunc.
	base := n
	if i := strings.LastIndexAny(n, "/\\"); i >= 0 {
		base = n[i+1:]
	}
	base = strings.TrimSpace(base)
	if base == "" || strings.HasPrefix(base, ".") || !plainComponent(base) {
		return nil
	}
	for _, r := range base {
		if unicode.IsControl(r) {
			return nil
		}
	}
	end := min(len(base), 150)
	for end > 0 && !utf8.ValidString(base[:end]) {
		end--
	}
	name := base[:end]
	return &name
}
func (a *Attachments) Upload(ctx context.Context, owner, thread string, req AttachmentReq) (assistantrepo.Attachment, error) {
	if _, e := a.threads.repo.GetThread(ctx, owner, thread); e != nil {
		return assistantrepo.Attachment{}, e
	}
	if len(req.ContentBase64) > (MaxAttachmentBytes/3+1)*4+16 {
		return assistantrepo.Attachment{}, core.Error{Kind: core.PayloadTooLarge, Detail: "attachment exceeds 20 MiB"}
	}
	encoded := strings.TrimSpace(req.ContentBase64)
	if strings.ContainsAny(encoded, "\r\n") {
		return assistantrepo.Attachment{}, core.Error{Kind: core.Invalid, Detail: "content_base64 is not valid base64"}
	}
	raw, e := base64.StdEncoding.Strict().DecodeString(encoded)
	if e != nil {
		return assistantrepo.Attachment{}, core.Error{Kind: core.Invalid, Detail: "content_base64 is not valid base64"}
	}
	if len(raw) > MaxAttachmentBytes {
		return assistantrepo.Attachment{}, core.Error{Kind: core.PayloadTooLarge, Detail: "attachment exceeds 20 MiB"}
	}
	name := SafeAttachmentName(req.Name)
	if name == nil {
		return assistantrepo.Attachment{}, core.Error{Kind: core.Invalid, Detail: "name must be a plain file name"}
	}
	id := core.NewID()
	inbox := a.Inbox(owner)
	if e = os.MkdirAll(inbox, 0777); e != nil {
		return assistantrepo.Attachment{}, core.Error{Kind: core.Internal, Detail: "inbox: " + e.Error()}
	}
	path := transcript.JoinPath(inbox, id+"-"+*name)
	if e = os.WriteFile(path, raw, 0666); e != nil {
		return assistantrepo.Attachment{}, core.Error{Kind: core.Internal, Detail: "inbox: " + e.Error()}
	}
	mime := "application/octet-stream"
	if req.MIME != nil && strings.TrimSpace(*req.MIME) != "" && len(*req.MIME) <= 200 {
		mime = *req.MIME
	}
	row := assistantrepo.Attachment{ID: id, Name: *name, Path: path, MIME: mime, Size: int64(len(raw))}
	if e = a.threads.repo.AddAttachment(ctx, owner, thread, row); e != nil {
		return assistantrepo.Attachment{}, e
	}
	return row, nil
}
func inInbox(inbox, path string) bool {
	parent := transcript.ParentPath(path)
	if parent == nil || !transcript.PathEqual(*parent, inbox) {
		return false
	}
	name := ""
	parts := strings.Split(path, "/")
	for i := len(parts) - 1; i >= 0; i-- {
		if parts[i] == "" || parts[i] == "." {
			continue
		}
		if parts[i] != ".." {
			name = parts[i]
		}
		break
	}
	return utf8.ValidString(name) && plainComponent(name)
}

// Source remove_file unlinks files/symlinks but cannot remove a directory. The
// lexical inbox boundary is deliberate and must not canonicalize elsewhere.
func (a *Attachments) RemoveFiles(owner string, paths []string) {
	inbox := a.Inbox(owner)
	for _, path := range paths {
		if !inInbox(inbox, path) {
			slog.Warn("assistant: attachment path outside the inbox; not removed", "path", path)
			continue
		}
		if e := unix.Unlink(path); e != nil && !errors.Is(e, unix.ENOENT) {
			slog.Warn("assistant: couldn't remove attachment file", "path", path, "error", e)
		}
	}
}
func OrphanInboxFiles(inbox string, keep []string, grace time.Duration) []string {
	out := []string{}
	dir, e := os.Open(inbox)
	if e != nil {
		return out
	}
	entries, e := dir.ReadDir(-1)
	dir.Close()
	if e != nil {
		return out
	}
	kept := map[string]bool{}
	for _, path := range keep {
		kept[path] = true
	}
	for _, entry := range entries {
		path := transcript.JoinPath(inbox, entry.Name())
		info, e := os.Lstat(path)
		if e != nil || !info.Mode().IsRegular() || !inInbox(inbox, path) {
			continue
		}
		if time.Since(info.ModTime()) >= grace && !kept[path] {
			out = append(out, path)
		}
	}
	return out
}

var inboxSweep = struct {
	sync.Mutex
	last time.Time
}{}

func (a *Attachments) SweepOrphans(ctx context.Context) {
	inboxSweep.Lock()
	now := time.Now()
	if !inboxSweep.last.IsZero() && now.Sub(inboxSweep.last) < InboxSweepEvery {
		inboxSweep.Unlock()
		return
	}
	inboxSweep.last = now
	inboxSweep.Unlock()
	root := transcript.JoinPath(a.threads.o.DataDir, "personal", "assistant")
	dir, e := os.Open(root)
	if e != nil {
		return
	}
	users, e := dir.ReadDir(-1)
	dir.Close()
	if e != nil {
		return
	}
	for _, user := range users {
		owner := user.Name()
		if !utf8.ValidString(owner) {
			continue
		}
		inbox := a.Inbox(owner)
		parent := transcript.ParentPath(inbox)
		if parent == nil || !transcript.PathEqual(*parent, transcript.JoinPath(root, owner)) {
			continue
		}
		keep, e := a.threads.repo.AttachmentPaths(ctx, owner)
		if e != nil {
			continue
		}
		for _, path := range OrphanInboxFiles(inbox, keep, InboxOrphanGrace) {
			if e := unix.Unlink(path); e != nil && !errors.Is(e, unix.ENOENT) {
				slog.Warn("assistant: couldn't remove orphan inbox file", "path", path, "error", e)
			}
		}
	}
}

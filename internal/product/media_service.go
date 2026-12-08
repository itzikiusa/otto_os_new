package product

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/productrepo"
	"otto/internal/sourcebase64"
	"otto/internal/state"
	"path/filepath"
	"strings"
	"syscall"
)

type MediaOptions struct {
	Store      *state.Store
	Repository *productrepo.Repository
	Events     *events.Bus
	DataDir    string
}

// MediaService borrows source file/SQL/event authorities and owns no background
// task. The host must join admitted requests before releasing these authorities.
type MediaService struct{ options MediaOptions }
type AttachmentUpload struct {
	Filename, Mime, DataB64 string
	Kind                    *string
}

func NewMediaService(o MediaOptions) (*MediaService, error) {
	if o.Store == nil || !o.Repository.UsesStore(o.Store) || o.Events == nil || !filepath.IsAbs(o.DataDir) {
		return nil, errors.New("Product media requires actual repository/events and captured absolute data directory")
	}
	return &MediaService{options: o}, nil
}
func (m *MediaService) UsesRepository(r *productrepo.Repository) bool {
	return m != nil && r != nil && m.options.Repository == r
}
func (m *MediaService) Load(ctx context.Context, id string) (productrepo.ProductAttachment, error) {
	a, e := m.options.Repository.GetAttachment(ctx, id)
	if e != nil {
		return productrepo.ProductAttachment{}, e
	}
	if a == nil {
		return productrepo.ProductAttachment{}, core.Error{Kind: core.NotFound, Detail: "attachment " + id}
	}
	return *a, nil
}
func (m *MediaService) Upload(ctx context.Context, sid, by string, req AttachmentUpload) (productrepo.ProductAttachment, error) {
	var zero productrepo.ProductAttachment
	story, e := m.options.Repository.GetStory(ctx, sid)
	if e != nil {
		return zero, e
	}
	invalid := func(s string) (productrepo.ProductAttachment, error) {
		return zero, core.Error{Kind: core.Invalid, Detail: s}
	}
	if !AttachmentAllowedMIME(req.Mime) {
		return invalid("disallowed content type: " + req.Mime)
	}
	b, e := sourcebase64.DecodeStandard(strings.TrimSpace(req.DataB64))
	if e != nil {
		return invalid("invalid base64: " + e.Error())
	}
	if len(b) == 0 {
		return invalid("empty attachment")
	}
	if len(b) > AttachmentMaxRawBytes {
		return invalid(fmt.Sprintf("attachment exceeds %d MB cap", AttachmentMaxRawBytes/(1024*1024)))
	}
	if !AttachmentSniffOK(req.Mime, b) {
		return invalid("file contents do not match the declared type")
	}
	id := core.NewID()
	relative := AttachmentRoot + "/" + sid + "/" + id + AttachmentExtension(req.Mime)
	dir, ok := confineDeletionJoin(AttachmentStorageRoot(m.options.DataDir), sid)
	if !ok {
		return invalid("unsafe story id " + sid)
	}
	if e = os.MkdirAll(dir, 0777); e != nil {
		return zero, mediaIOError("create attachment dir", e)
	}
	full, ok := confineDeletionJoin(m.options.DataDir, relative)
	if !ok {
		return invalid("unsafe story id " + sid)
	}
	if e = os.WriteFile(full, b, 0666); e != nil {
		return zero, mediaIOError("write attachment", e)
	}
	kind := AttachmentDefaultKind(req.Mime)
	if req.Kind != nil && strings.TrimSpace(*req.Kind) != "" {
		kind = *req.Kind
	}
	return m.options.Repository.CreateAttachment(ctx, productrepo.NewAttachment{StoryID: story.ID, WorkspaceID: story.WorkspaceID, Filename: AttachmentFilename(req.Filename), Mime: req.Mime, SizeBytes: int64(len(b)), StoragePath: relative, Kind: kind, Source: "user", CreatedBy: by})
}
func (m *MediaService) Read(_ context.Context, a productrepo.ProductAttachment) ([]byte, error) {
	full, ok := confineDeletionJoin(m.options.DataDir, a.StoragePath)
	if !ok {
		return nil, core.Error{Kind: core.Forbidden, Detail: "attachment path escapes the data dir"}
	}
	if !AttachmentPathWithin(AttachmentStorageRoot(m.options.DataDir), full) {
		return nil, core.Error{Kind: core.Forbidden, Detail: "attachment path escapes the attachments root"}
	}
	b, e := os.ReadFile(full)
	if e != nil {
		return nil, core.Error{Kind: core.NotFound, Detail: "attachment file " + a.ID}
	}
	return b, nil
}

// PublishContent stages a complete immutable revision before the same actual
// repository CAS. Failed publication removes only its new revision; prior
// revisions remain available to readers until source story cleanup.
func (m *MediaService) PublishContent(ctx context.Context, previous productrepo.ProductAttachment, b []byte, conditional bool, meta *string) (productrepo.ProductAttachment, error) {
	var zero productrepo.ProductAttachment
	relative := AttachmentRoot + "/" + previous.StoryID + "/" + previous.ID + "-" + core.NewID() + AttachmentExtension(previous.Mime)
	full, ok := confineDeletionJoin(m.options.DataDir, relative)
	if !ok {
		return zero, core.Error{Kind: core.Forbidden, Detail: "attachment path escapes the data dir"}
	}
	if !AttachmentPathWithin(AttachmentStorageRoot(m.options.DataDir), full) {
		return zero, core.Error{Kind: core.Forbidden, Detail: "attachment path escapes the attachments root"}
	}
	if e := os.MkdirAll(capturedProductParent(full), 0777); e != nil {
		return zero, mediaIOError("create attachment dir", e)
	}
	if e := os.WriteFile(full, b, 0666); e != nil {
		_ = syscall.Unlink(full)
		return zero, mediaIOError("stage attachment", e)
	}
	digest := sha256.Sum256(b)
	updated, e := m.options.Repository.PublishAttachmentContent(ctx, previous, relative, int64(len(b)), hex.EncodeToString(digest[:]), conditional, meta)
	if e != nil {
		_ = syscall.Unlink(full)
	}
	return updated, e
}
func (m *MediaService) PutContent(ctx context.Context, a productrepo.ProductAttachment, base *string, encoded string) (productrepo.ProductAttachment, error) {
	if e := CheckAttachmentBaseUpdatedAt(base, a.UpdatedAt); e != nil {
		return productrepo.ProductAttachment{}, e
	}
	b, e := AttachmentDecodeContent(a.Mime, encoded)
	if e != nil {
		return productrepo.ProductAttachment{}, e
	}
	conditional := base != nil && strings.TrimSpace(*base) != ""
	updated, e := m.PublishContent(ctx, a, b, conditional, a.MetaJSON)
	if e != nil {
		return updated, e
	}
	format := a.Mime
	if f, ok := DesignFormatFromMIME(a.Mime); ok {
		format = f.String()
	}
	_, _ = m.options.Events.Publish(events.MockupUpdated{WorkspaceID: a.WorkspaceID, StoryID: a.StoryID, AttachmentID: a.ID, Format: format, Content: AttachmentEventContent(a.Mime, b)})
	return updated, nil
}
func (m *MediaService) Delete(ctx context.Context, a productrepo.ProductAttachment) error {
	if e := m.options.Repository.DeleteAttachment(ctx, a.ID); e != nil {
		return e
	}
	if full, ok := confineDeletionJoin(m.options.DataDir, a.StoragePath); ok && AttachmentPathWithin(AttachmentStorageRoot(m.options.DataDir), full) {
		_ = syscall.Unlink(full)
	}
	return nil
}
func mediaIOError(prefix string, err error) error {
	var errno syscall.Errno
	message := err.Error()
	if errors.As(err, &errno) {
		s := errno.Error()
		if s != "" {
			s = strings.ToUpper(s[:1]) + s[1:]
		}
		message = fmt.Sprintf("%s (os error %d)", s, errno)
	}
	return core.Error{Kind: core.Internal, Detail: prefix + ": " + message}
}

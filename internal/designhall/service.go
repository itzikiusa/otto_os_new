package designhall

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/rustdebug"
	"otto/internal/rustutf8"
	"path/filepath"
	"strconv"
	"strings"
)

const MaxDetailContent = 256 * 1024
const MaxProvenanceBytes = 16 * 1024
const MaxMetaBytes = 32 * 1024
const MaxSignalPayloadBytes = 8 * 1024
const MaxRenderDepth = 4
const adjacencyCap = 2000

type Service struct {
	store   *Store
	blobs   *BlobStore
	dataDir string
	bus     *events.Bus
}

func NewService(store *Store, data string, bus *events.Bus) *Service {
	return &Service{store: store, dataDir: data, blobs: NewBlobStore(filepath.Join(data, "design", "blobs")), bus: bus}
}
func (s *Service) Store() *Store     { return s.store }
func (s *Service) Blobs() *BlobStore { return s.blobs }
func (s *Service) DataDir() string   { return s.dataDir }
func (s *Service) Root() string      { return filepath.Join(s.dataDir, "design") }
func (s *Service) Bus() *events.Bus  { return s.bus }
func (s *Service) emit(e events.Event) {
	if s.bus != nil {
		_, _ = s.bus.Publish(e)
	}
}

// WorkFile uses lexical source confine_join only. It deliberately does not add
// blanket symlink restrictions to inherited working-copy behavior.
func (s *Service) WorkFile(a DesignArtifact) *string {
	spec := Spec(a.Format)
	if spec == nil || spec.Encoding == EncodingBinary || filepath.IsAbs(a.ID) || strings.ContainsRune(a.ID, 0) {
		return nil
	}
	for _, c := range strings.Split(a.ID, "/") {
		if c == ".." {
			return nil
		}
	}
	p := filepath.Join(s.Root(), a.ID, "work", spec.FileName)
	return &p
}

type ForkFrom struct {
	ArtifactID string
	VersionID  *string
}
type CreateInput struct {
	WorkspaceID       string
	ProjectID, Studio *string
	Format, Title     string
	Tags              []string
	Meta              json.RawMessage
	Content           []byte
	StoryID           *string
	DerivedFrom       *ForkFrom
	CreatedBy         string
	Author            Author
	Message           *string
	Source            *SourceKey
	CreatedAt         *chronotime.Time
	VersionKind       *string
	Validate          bool
}
type SaveOptions struct {
	Base            *string
	Kind            string
	Author          Author
	Message         string
	Provenance      json.RawMessage
	Force, Validate bool
	Change          string
}
type BrokenRef struct {
	URI     string  `json:"uri"`
	SrcNode *string `json:"src_node"`
	Reason  string  `json:"reason"`
}
type LinkReport struct {
	Extracted     int         `json:"extracted"`
	Broken        []BrokenRef `json:"broken"`
	Cycles        []string    `json:"cycles"`
	DepthExceeded []string    `json:"depth_exceeded"`
}

func emptyLinkReport() LinkReport {
	return LinkReport{Broken: []BrokenRef{}, Cycles: []string{}, DepthExceeded: []string{}}
}

type SaveResult struct {
	Artifact DesignArtifact `json:"artifact"`
	Version  DesignVersion  `json:"version"`
	Created  bool           `json:"created"`
	Links    LinkReport     `json:"links"`
}
type ArtifactDetail struct {
	Artifact         DesignArtifact `json:"artifact"`
	Head             *DesignVersion `json:"head"`
	Approved         *DesignVersion `json:"approved"`
	LinksOut         int64          `json:"links_out"`
	LinksIn          int64          `json:"links_in"`
	WorkPath         *string        `json:"work_path"`
	ThumbnailPath    *string        `json:"thumbnail_path"`
	Content          *string        `json:"content"`
	ContentVersionID *string        `json:"content_version_id"`
	ContentTruncated bool           `json:"content_truncated"`
}

func (s *Service) VersionBytes(ctx context.Context, v DesignVersion) ([]byte, error) {
	return s.blobs.Get(ctx, v.BlobSHA256)
}
func (s *Service) HeadVersion(ctx context.Context, a DesignArtifact) (DesignVersion, error) {
	if a.HeadVersionID == nil {
		return DesignVersion{}, core.Error{Kind: core.NotFound, Detail: "design artifact " + a.ID + " has no content yet"}
	}
	v, e := s.store.GetVersion(ctx, *a.HeadVersionID)
	if e != nil {
		return DesignVersion{}, e
	}
	if v == nil {
		return DesignVersion{}, core.Error{Kind: core.NotFound, Detail: "design version " + *a.HeadVersionID}
	}
	return *v, nil
}
func (s *Service) HeadContent(ctx context.Context, a DesignArtifact) (DesignVersion, []byte, error) {
	v, e := s.HeadVersion(ctx, a)
	if e != nil {
		return v, nil, e
	}
	b, e := s.VersionBytes(ctx, v)
	return v, b, e
}
func (s *Service) WorkingBytes(ctx context.Context, a DesignArtifact) ([]byte, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	if p := s.WorkFile(a); p != nil {
		if b, e := os.ReadFile(*p); e == nil {
			return b, nil
		}
	}
	_, b, e := s.HeadContent(ctx, a)
	return b, e
}
func (s *Service) ResolveVersion(ctx context.Context, a DesignArtifact, selector string) (DesignVersion, error) {
	seq := strings.TrimPrefix(selector, "v")
	var v *DesignVersion
	var e error
	if n, err := strconv.ParseInt(seq, 10, 64); err == nil {
		v, e = s.store.GetVersionBySeq(ctx, a.ID, n)
	} else {
		v, e = s.store.GetVersion(ctx, selector)
		if v != nil && v.ArtifactID != a.ID {
			v = nil
		}
	}
	if e != nil {
		return DesignVersion{}, e
	}
	if v == nil {
		return DesignVersion{}, core.Error{Kind: core.NotFound, Detail: fmt.Sprintf("version %s of design artifact %s", selector, a.ID)}
	}
	return *v, nil
}
func (s *Service) Detail(ctx context.Context, a DesignArtifact) (ArtifactDetail, error) {
	d := ArtifactDetail{Artifact: a, WorkPath: s.WorkFile(a)}
	var e error
	if a.HeadVersionID != nil {
		d.Head, e = s.store.GetVersion(ctx, *a.HeadVersionID)
		if e != nil {
			return d, e
		}
	}
	if a.ApprovedVersionID != nil {
		d.Approved, e = s.store.GetVersion(ctx, *a.ApprovedVersionID)
		if e != nil {
			return d, e
		}
	}
	d.LinksOut, d.LinksIn, e = s.store.LinkCounts(ctx, a.ID)
	if e != nil {
		return d, e
	}
	if a.ThumbBlob != nil && IsSHA(*a.ThumbBlob) {
		p := filepath.Join(s.blobs.Root(), *a.ThumbBlob)
		d.ThumbnailPath = &p
	}
	return d, nil
}
func (s *Service) WithContent(ctx context.Context, d ArtifactDetail, selector *string) (ArtifactDetail, error) {
	v := d.Head
	if selector != nil {
		version, e := s.ResolveVersion(ctx, d.Artifact, *selector)
		if e != nil {
			return d, e
		}
		v = &version
	}
	if v == nil {
		return d, nil
	}
	spec := Spec(d.Artifact.Format)
	if spec != nil && spec.Encoding != EncodingBinary {
		b, e := s.VersionBytes(ctx, *v)
		if e != nil {
			return d, e
		}
		text := rustutf8.Lossy(b)
		if len(text) > MaxDetailContent {
			text = text[:utf8Cut(text, MaxDetailContent)]
			d.ContentTruncated = true
		}
		d.Content = &text
	}
	d.ContentVersionID = &v.ID
	return d, nil
}
func (s *Service) RestoreVersion(ctx context.Context, a DesignArtifact, v DesignVersion, base *string, author Author, message *string) (SaveResult, error) {
	b, e := s.VersionBytes(ctx, v)
	if e != nil {
		return SaveResult{}, e
	}
	msg := ""
	if message != nil {
		msg = takeChars(strings.TrimSpace(*message), 2000)
	}
	if msg == "" {
		msg = fmt.Sprintf("Restored v%d", v.Seq)
	}
	p, _ := json.Marshal(map[string]any{"restored_from": v.ID, "restored_seq": v.Seq})
	return s.CommitBytes(ctx, a, b, SaveOptions{Base: base, Kind: "restore", Author: author, Message: msg, Provenance: p, Change: "content"})
}
func formatError(format string) error {
	return invalidContent("unknown design format " + rustdebug.Quote(format))
}

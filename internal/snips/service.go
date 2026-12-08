// Package snips ports the source file-backed ephemeral screenshot store. It
// intentionally has no SQLite DAO: original, annotation and JSON sidecar are
// the authoritative files under the explicitly owned data directory.
package snips

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"otto/internal/core"
	"otto/internal/serdejson"
	"otto/internal/sourcebase64"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"time"
)

const MaxRawBytes = 25 * 1024 * 1024
const MaxBodyBytes = 40 * 1024 * 1024

var captureActive atomic.Bool
var lastPrune atomic.Int64

type Snip struct {
	ID           string `json:"id"`
	CreatedAt    string `json:"created_at"`
	Width        uint32 `json:"width"`
	Height       uint32 `json:"height"`
	Source       string `json:"source"`
	HasAnnotated bool   `json:"has_annotated"`
	Path         string `json:"path"`
}
type CaptureResult struct {
	Cancelled bool  `json:"cancelled"`
	Snip      *Snip `json:"snip"`
}
type Options struct {
	LookupEnv func(string) (string, bool)
	Now       func() time.Time
}
type Service struct {
	dir           string
	env           func(string) (string, bool)
	now           func() time.Time
	captureActive *atomic.Bool
	lastPrune     *atomic.Int64
}

func New(dataDir string, o Options) (*Service, error) {
	if dataDir == "" {
		return nil, errors.New("snips requires an owned data directory")
	}
	root, err := filepath.Abs(dataDir)
	if err != nil {
		return nil, err
	}
	if o.LookupEnv == nil {
		o.LookupEnv = os.LookupEnv
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	return &Service{dir: filepath.Join(root, "snips"), env: o.LookupEnv, now: o.Now, captureActive: &captureActive, lastPrune: &lastPrune}, nil
}
func problem(kind core.Kind, detail string) error { return core.Error{Kind: kind, Detail: detail} }
func internal(prefix string, err error) error     { return problem(core.Internal, prefix+": "+err.Error()) }
func ValidID(id string) bool {
	if len(id) < 8 || len(id) > 64 {
		return false
	}
	for _, b := range []byte(id) {
		if !(b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9') {
			return false
		}
	}
	return true
}
func (s *Service) file(id, ext string) (string, error) {
	if !ValidID(id) {
		return "", problem(core.NotFound, "snip "+id)
	}
	return filepath.Join(s.dir, id+"."+ext), nil
}
func Dimensions(b []byte) (uint32, uint32, bool) {
	if len(b) < 24 || string(b[:8]) != "\x89PNG\r\n\x1a\n" || string(b[12:16]) != "IHDR" {
		return 0, 0, false
	}
	w, h := binary.BigEndian.Uint32(b[16:20]), binary.BigEndian.Uint32(b[20:24])
	return w, h, w > 0 && h > 0
}
func ValidatePNG(b []byte) ([]byte, error) {
	if len(b) > MaxRawBytes {
		return nil, problem(core.Invalid, "image exceeds 25 MB cap")
	}
	if _, _, ok := Dimensions(b); !ok {
		return nil, problem(core.Invalid, "payload is not a PNG image")
	}
	return b, nil
}

var envelope = serdejson.Schema{Name: "Envelope", Fields: []serdejson.Field{{Name: "data_b64", Kind: serdejson.String, Required: true}}}
var sidecar = serdejson.Schema{Name: "Snip", Fields: []serdejson.Field{{Name: "id", Kind: serdejson.String, Required: true}, {Name: "created_at", Kind: serdejson.String, Required: true}, {Name: "width", Kind: serdejson.Uint32, Required: true}, {Name: "height", Kind: serdejson.Uint32, Required: true}, {Name: "source", Kind: serdejson.String, Required: true}, {Name: "has_annotated", Kind: serdejson.Bool, Default: true}, {Name: "path", Kind: serdejson.String, Default: true}}}

func BodyPNG(contentType string, b []byte) ([]byte, error) {
	if strings.HasPrefix(contentType, "image/png") || strings.HasPrefix(contentType, "application/octet-stream") {
		return ValidatePNG(b)
	}
	fields, failure := serdejson.Parse(b, envelope)
	if failure != nil {
		return nil, problem(core.Invalid, "expected image/png or {data_b64} JSON: "+failure.Error())
	}
	var data string
	_ = json.Unmarshal(fields["data_b64"], &data)
	decoded, err := sourcebase64.DecodeStandard(strings.TrimSpace(data))
	if err != nil {
		return nil, problem(core.Invalid, "invalid base64: "+err.Error())
	}
	return ValidatePNG(decoded)
}
func decodeSidecar(b []byte) (Snip, error) {
	fields, failure := serdejson.Parse(b, sidecar)
	if failure != nil {
		return Snip{}, internal("snip sidecar", failure)
	}
	normalized, _ := json.Marshal(fields)
	var item Snip
	err := json.Unmarshal(normalized, &item)
	return item, err
}
func (s *Service) Load(ctx context.Context, id string) (Snip, error) {
	if err := ctx.Err(); err != nil {
		return Snip{}, err
	}
	path, err := s.file(id, "json")
	if err != nil {
		return Snip{}, err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return Snip{}, problem(core.NotFound, "snip "+id)
	}
	item, err := decodeSidecar(raw)
	if err != nil {
		return Snip{}, err
	}
	annotated, _ := s.file(id, "annotated.png")
	_, err = os.Stat(annotated)
	item.HasAnnotated = err == nil
	item.Path, _ = s.file(id, "png")
	return item, nil
}
func (s *Service) store(ctx context.Context, b []byte, source string) (Snip, error) {
	if err := ctx.Err(); err != nil {
		return Snip{}, err
	}
	w, h, ok := Dimensions(b)
	if !ok {
		return Snip{}, problem(core.Invalid, "payload is not a PNG image")
	}
	id := core.NewID()
	if err := os.MkdirAll(s.dir, 0755); err != nil {
		return Snip{}, internal("create snips dir", err)
	}
	path, _ := s.file(id, "png")
	if err := os.WriteFile(path, b, 0644); err != nil {
		return Snip{}, internal("write snip", err)
	}
	clock := s.now().UTC()
	timestamp := clock.Format("2006-01-02T15:04:05")
	nanos := clock.Nanosecond()
	switch {
	case nanos == 0:
	case nanos%1000000 == 0:
		timestamp += fmt.Sprintf(".%03d", nanos/1000000)
	case nanos%1000 == 0:
		timestamp += fmt.Sprintf(".%06d", nanos/1000)
	default:
		timestamp += fmt.Sprintf(".%09d", nanos)
	}
	timestamp += "+00:00"
	item := Snip{ID: id, CreatedAt: timestamp, Width: w, Height: h, Source: source, Path: path}
	raw, err := json.Marshal(item)
	if err != nil {
		return Snip{}, internal("encode snip sidecar", err)
	}
	meta, _ := s.file(id, "json")
	if err = os.WriteFile(meta, raw, 0644); err != nil {
		return Snip{}, internal("write snip sidecar", err)
	}
	s.prune()
	return item, nil
}
func (s *Service) Upload(ctx context.Context, b []byte) (Snip, error) {
	b, err := ValidatePNG(b)
	if err != nil {
		return Snip{}, err
	}
	item, err := s.store(ctx, b, "upload")
	if err == nil {
		s.clipboard(ctx, item.Path)
	}
	return item, err
}
func (s *Service) List(ctx context.Context) ([]Snip, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	items := []Snip{}
	entries, _ := os.ReadDir(s.dir)
	for _, entry := range entries {
		if id, ok := strings.CutSuffix(entry.Name(), ".json"); ok {
			if item, err := s.Load(ctx, id); err == nil {
				items = append(items, item)
			}
		}
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].CreatedAt > items[j].CreatedAt })
	if len(items) > 100 {
		items = items[:100]
	}
	return items, nil
}
func (s *Service) Image(ctx context.Context, id string, annotated bool) (string, error) {
	item, err := s.Load(ctx, id)
	if err != nil {
		return "", err
	}
	ext := "png"
	if annotated {
		ext = "annotated.png"
	}
	return s.file(item.ID, ext)
}
func (s *Service) Annotate(ctx context.Context, id string, b []byte) (bool, error) {
	item, err := s.Load(ctx, id)
	if err != nil {
		return false, err
	}
	b, err = ValidatePNG(b)
	if err != nil {
		return false, err
	}
	path, err := s.file(item.ID, "annotated.png")
	if err != nil {
		return false, err
	}
	if err = os.WriteFile(path, b, 0644); err != nil {
		return false, internal("write annotated snip", err)
	}
	return s.clipboard(ctx, path), nil
}
func (s *Service) Copy(ctx context.Context, id string) (bool, error) {
	item, err := s.Load(ctx, id)
	if err != nil {
		return false, err
	}
	ext := "png"
	if item.HasAnnotated {
		ext = "annotated.png"
	}
	path, err := s.file(item.ID, ext)
	if err != nil {
		return false, err
	}
	return s.clipboard(ctx, path), nil
}
func (s *Service) Delete(ctx context.Context, id string) error {
	item, err := s.Load(ctx, id)
	if err != nil {
		return err
	}
	for _, ext := range []string{"png", "annotated.png"} {
		path, err := s.file(item.ID, ext)
		if err != nil {
			return err
		}
		_ = os.Remove(path)
	}
	path, err := s.file(item.ID, "json")
	if err != nil {
		return err
	}
	if err = os.Remove(path); err != nil {
		return internal("delete snip", err)
	}
	return nil
}
func (s *Service) clipboard(ctx context.Context, path string) bool {
	raw, err := os.ReadFile(path)
	if err == nil {
		tmp := filepath.Join(s.dir, "clipboard-last."+core.NewID()+".tmp")
		if os.WriteFile(tmp, raw, 0644) == nil {
			if os.Rename(tmp, filepath.Join(s.dir, "clipboard-last.png")) != nil {
				_ = os.Remove(tmp)
			}
		}
	}
	isolation, _ := s.env("OTTO_E2E")
	isolation = strings.TrimSpace(isolation)
	if isolation == "1" || strings.EqualFold(isolation, "true") {
		return true
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	script := "on run argv\nset the clipboard to (read (POSIX file (item 1 of argv)) as «class PNGf»)\nend run"
	return exec.CommandContext(ctx, "/usr/bin/osascript", "-e", script, path).Run() == nil
}
func (s *Service) Capture(ctx context.Context) (CaptureResult, error) {
	if !s.captureActive.CompareAndSwap(false, true) {
		return CaptureResult{}, problem(core.Conflict, "a screen capture is already in progress")
	}
	defer s.captureActive.Store(false)
	if err := os.MkdirAll(s.dir, 0755); err != nil {
		return CaptureResult{}, internal("create snips dir", err)
	}
	out := filepath.Join(s.dir, "capture-"+core.NewID()+".pending.png")
	defer os.Remove(out)
	captureCtx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()
	var cmd *exec.Cmd
	if script, ok := s.env("OTTO_SNIP_CAPTURE_CMD"); ok {
		cmd = exec.CommandContext(captureCtx, "/bin/sh", "-c", script, "sh", out)
	} else {
		cmd = exec.CommandContext(captureCtx, "/usr/sbin/screencapture", "-i", "-t", "png", out)
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	err := cmd.Run()
	if captureCtx.Err() != nil {
		return CaptureResult{}, problem(core.Internal, "screen capture timed out")
	}
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		return CaptureResult{}, internal("launch screen capture", err)
	}
	b, _ := os.ReadFile(out)
	if _, _, ok := Dimensions(b); len(b) > 0 && ok {
		item, err := s.store(ctx, b, "capture")
		if err != nil {
			return CaptureResult{}, err
		}
		s.clipboard(ctx, item.Path)
		return CaptureResult{Snip: &item}, nil
	}
	message := strings.ToLower(stderr.String())
	if strings.Contains(message, "authoriz") || strings.Contains(message, "permission") || strings.Contains(message, "declined") {
		return CaptureResult{}, problem(core.Internal, "screen capture was blocked by macOS. Grant Screen Recording to \"ottod\" in System Settings → Privacy & Security → Screen Recording, then retry.")
	}
	return CaptureResult{Cancelled: true}, nil
}
func (s *Service) prune() {
	now := s.now()
	last := s.lastPrune.Load()
	if now.Unix()-last < 3600 || !s.lastPrune.CompareAndSwap(last, now.Unix()) {
		return
	}
	entries, _ := os.ReadDir(s.dir)
	for _, entry := range entries {
		name := entry.Name()
		path := filepath.Join(s.dir, name)
		if strings.HasSuffix(name, ".pending.png") || strings.HasSuffix(name, ".tmp") {
			if stat, err := os.Stat(path); err == nil && stat.ModTime().Before(now.Add(-time.Hour)) {
				_ = os.Remove(path)
			}
			continue
		}
		id, ok := strings.CutSuffix(name, ".json")
		if !ok {
			continue
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		item, err := decodeSidecar(raw)
		if err != nil {
			continue
		}
		created, err := time.Parse(time.RFC3339Nano, item.CreatedAt)
		if err != nil || !created.Before(now.Add(-14*24*time.Hour)) {
			continue
		}
		png, e1 := s.file(id, "png")
		annotation, e2 := s.file(id, "annotated.png")
		meta, e3 := s.file(id, "json")
		if e1 != nil || e2 != nil || e3 != nil {
			continue
		}
		if stat, err := os.Stat(annotation); err == nil && !stat.ModTime().Before(now.Add(-14*24*time.Hour)) {
			continue
		}
		_ = os.Remove(png)
		_ = os.Remove(annotation)
		_ = os.Remove(meta)
	}
}

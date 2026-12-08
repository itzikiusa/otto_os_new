package session

import (
	"context"
	"encoding/json"
	"github.com/google/uuid"
	"os"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"otto/internal/rooms/session/engines"
	"otto/internal/rooms/session/recap"
	"otto/internal/serdejson"
	"otto/internal/settings"
	"path/filepath"
	"time"
)

var recapSettingsSchema = serdejson.Schema{Name: "RecapEngineSettings", DenyUnknown: true, Fields: []serdejson.Field{{Name: "whisper_executable", Kind: serdejson.String, Required: true}, {Name: "whisper_model", Kind: serdejson.String, Required: true}, {Name: "language", Kind: serdejson.String, Required: true}, {Name: "threads", Kind: serdejson.Uint8, Required: true}}}

func recapSettingsFields(fields map[string]json.RawMessage) (engines.Config, error) {
	v := orderedjson.New()
	for _, f := range recapSettingsSchema.Fields {
		v.Set(f.Name, fields[f.Name])
	}
	raw, e := orderedjson.Marshal(v)
	if e != nil {
		return engines.Config{}, e
	}
	var c engines.Config
	e = json.Unmarshal(raw, &c)
	return c, e
}
func DecodeRecapSettings(raw []byte) (engines.Config, *serdejson.Error) {
	fields, e := serdejson.Parse(raw, recapSettingsSchema)
	if e != nil {
		return engines.Config{}, e
	}
	c, failure := recapSettingsFields(fields)
	if failure != nil {
		return engines.Config{}, &serdejson.Error{Category: serdejson.Data, Message: failure.Error()}
	}
	return c, nil
}
func (s *Service) recapSettings(ctx context.Context) (engines.Config, error) {
	raw, e := settings.New(s.store).Get(ctx, "room_recap_engine")
	if e != nil {
		return engines.Config{}, e
	}
	if raw == nil {
		return engines.Config{Language: "auto", Threads: 2}, nil
	}
	value, e := orderedjson.Decode(raw)
	if e != nil {
		return engines.Config{}, core.Error{Kind: core.Internal, Detail: e.Error()}
	}
	fields, failure := serdejson.ParseContentValue(value, recapSettingsSchema)
	if failure != nil {
		return engines.Config{}, core.Error{Kind: core.Internal, Detail: failure.Plain()}
	}
	c, e := recapSettingsFields(fields)
	if e != nil {
		return engines.Config{}, core.Error{Kind: core.Internal, Detail: e.Error()}
	}
	return c, nil
}
func (s *Service) RecapSettings(parent context.Context) (engines.Config, error) {
	ctx, release, e := s.admitOperation(parent)
	if e != nil {
		return engines.Config{}, e
	}
	defer release()
	return s.recapSettings(ctx)
}
func (s *Service) PutRecapSettings(parent context.Context, c engines.Config) (engines.Config, error) {
	ctx, release, e := s.admitOperation(parent)
	if e != nil {
		return engines.Config{}, e
	}
	defer release()
	if c.Threads < 1 || c.Threads > 4 || !(c.Language == "auto" || c.Language == "en" || c.Language == "he") {
		return engines.Config{}, invalid("Use absolute executable/model paths, auto/en/he language and 1–4 threads")
	}
	for _, p := range []string{c.WhisperExecutable, c.WhisperModel} {
		if len(p) > 4096 || p != "" && !filepath.IsAbs(p) {
			return engines.Config{}, invalid("Use absolute executable/model paths, auto/en/he language and 1–4 threads")
		}
	}
	raw, e := orderedjson.Marshal(c)
	if e != nil {
		return engines.Config{}, e
	}
	if e = settings.New(s.store).Put(ctx, "room_recap_engine", raw); e != nil {
		return engines.Config{}, e
	}
	return c, nil
}
func (s *Service) RecapCapabilities(parent context.Context) (engines.Capability, error) {
	ctx, release, e := s.admitOperation(parent)
	if e != nil {
		return engines.Capability{}, e
	}
	defer release()
	c, e := s.recapSettings(ctx)
	if e != nil {
		return engines.Capability{}, e
	}
	return engines.Capabilities(ctx, c)
}
func (s *Service) archiveStore() (*recap.Store, error) {
	s.archivesMu.Lock()
	defer s.archivesMu.Unlock()
	if s.archives != nil {
		return s.archives, nil
	}
	a, e := recap.OpenStore(filepath.Join(s.dataDir, "room-recaps"))
	if e != nil {
		return nil, e
	}
	s.archives = a
	return a, nil
}
func (s *Service) Recaps(parent context.Context, owner string) ([]recap.Metadata, error) {
	_, release, e := s.admitOperation(parent)
	if e != nil {
		return nil, e
	}
	defer release()
	disk, e := s.archiveStore()
	if e != nil {
		return nil, e
	}
	return disk.List(owner), nil
}
func (s *Service) RecapDetail(parent context.Context, owner, id string, after uint64, limit int) (recap.Detail, error) {
	ctx, release, e := s.admitOperation(parent)
	if e != nil {
		return recap.Detail{}, e
	}
	defer release()
	disk, e := s.archiveStore()
	if e != nil {
		return recap.Detail{}, e
	}
	return disk.Detail(ctx, id, owner, after, limit, s.archiveIndex)
}
func (s *Service) RecapRevision(parent context.Context, owner, id string) (recap.Revision, error) {
	_, release, e := s.admitOperation(parent)
	if e != nil {
		return recap.Revision{}, e
	}
	defer release()
	disk, e := s.archiveStore()
	if e != nil {
		return recap.Revision{}, e
	}
	return disk.Revision(id, owner)
}
func (s *Service) RecapImage(parent context.Context, owner, id, image string) ([]byte, error) {
	_, release, e := s.admitOperation(parent)
	if e != nil {
		return nil, e
	}
	defer release()
	disk, e := s.archiveStore()
	if e != nil {
		return nil, e
	}
	a, e := disk.Get(id, owner)
	if e != nil {
		return nil, e
	}
	return a.Image(image)
}

type RecapExport struct {
	File   *os.File
	Extent uint64
	Tail   []byte
}

func (s *Service) RecapExport(parent context.Context, owner, id string) (RecapExport, error) {
	ctx, release, e := s.admitOperation(parent)
	if e != nil {
		return RecapExport{}, e
	}
	defer release()
	disk, e := s.archiveStore()
	if e != nil {
		return RecapExport{}, e
	}
	if s.archiveIndex != nil {
		file, extent, tail, err := disk.OpenExport(ctx, id, owner, s.archiveIndex)
		if err != nil {
			return RecapExport{}, err
		}
		return RecapExport{file, extent, tail}, nil
	}
	a, e := disk.Get(id, owner)
	if e != nil {
		return RecapExport{}, e
	}
	path, e := a.EventsPath()
	if e != nil {
		return RecapExport{}, e
	}
	file, e := os.Open(path)
	if e != nil {
		return RecapExport{}, core.Error{Kind: core.Internal, Detail: e.Error()}
	}
	extent, tail, e := a.ExportExtent()
	if e != nil {
		file.Close()
		return RecapExport{}, e
	}
	return RecapExport{file, extent, tail}, nil
}

// CreateRecap opens the owner's live archive. Consent and capture begin only
// through subsequent room actions, never as a side effect of creation.
func (s *Service) CreateRecap(parent context.Context, owner, id string, allowUnavailableSpeech bool) (recap.Metadata, error) {
	ctx, release, e := s.admitOperation(parent)
	if e != nil {
		return recap.Metadata{}, e
	}
	defer release()
	room, e := s.registry.Get(id)
	if e != nil {
		return recap.Metadata{}, e
	}
	room.mu.Lock()
	if room.owner != owner {
		room.mu.Unlock()
		return recap.Metadata{}, forbidden("Only the room owner can create recaps")
	}
	e = room.live()
	room.mu.Unlock()
	if e != nil {
		return recap.Metadata{}, e
	}
	cfg, e := s.recapSettings(ctx)
	if e != nil {
		return recap.Metadata{}, e
	}
	capabilities, e := engines.Capabilities(ctx, cfg)
	if e != nil {
		return recap.Metadata{}, e
	}
	if !capabilities.SpeechReady && !allowUnavailableSpeech {
		return recap.Metadata{}, conflict("Local speech recognition is unavailable. Configure it or explicitly allow a recap with missing speech.")
	}
	disk, e := s.archiveStore()
	if e != nil {
		return recap.Metadata{}, e
	}
	disk.Creation.Lock()
	defer disk.Creation.Unlock()
	room.mu.Lock()
	if e = room.live(); e != nil {
		room.mu.Unlock()
		return recap.Metadata{}, e
	}
	if room.capture != nil && room.capture.view.State != recap.Stopped {
		room.mu.Unlock()
		return recap.Metadata{}, conflict("This room already has an active recap")
	}
	handle := s.manager.LiveHandle(room.session)
	if handle == nil || handle.SpawnSeq() != room.spawnSeq || handle.HasExited() {
		room.mu.Unlock()
		return recap.Metadata{}, conflict("The shared process is no longer live")
	}
	stamp, _ := chronotime.FromTime(time.Now())
	now := stamp.RFC3339()
	metadata := recap.Metadata{ID: uuid.NewString(), OwnerID: room.owner, RoomID: room.id, SessionID: room.session, SessionTitle: room.title, CreatedAt: now, UpdatedAt: now, Status: recap.AwaitingConsent, CaptureEpoch: 1, QuotaBytes: recap.Quota, SpeechAvailable: capabilities.SpeechReady, SummaryStatus: recap.SummaryIdle}
	if !capabilities.SpeechReady {
		reason := "Local speech recognition unavailable"
		if capabilities.ConfigurationError != nil {
			reason = *capabilities.ConfigurationError
		}
		metadata.SpeechError = &reason
	}
	room.mu.Unlock()
	a, e := disk.Create(metadata)
	if e != nil {
		return recap.Metadata{}, e
	}
	room.mu.Lock()
	if room.live() != nil || handle.HasExited() {
		room.mu.Unlock()
		reason := "Room ended during recap creation"
		if e = a.Transition(recap.Capture{ID: metadata.ID, State: recap.Stopped, Epoch: 2, ConsentedMemberIDs: []string{}, Reason: &reason}); e != nil {
			return recap.Metadata{}, e
		}
		return recap.Metadata{}, conflict(reason)
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		room.mu.Unlock()
		reason := "Room ended during recap creation"
		_ = a.Transition(recap.Capture{ID: metadata.ID, State: recap.Stopped, Epoch: 2, ConsentedMemberIDs: []string{}, Reason: &reason})
		return recap.Metadata{}, conflict(reason)
	}
	old := room.capture
	c := newCaptureQueue(room, a)
	c.handle = handle
	c.publish(nil)
	room.capture = c
	s.captures[c] = struct{}{}
	s.mu.Unlock()
	room.changed()
	room.mu.Unlock()
	if old != nil {
		old.close()
	}
	return a.Metadata(), nil
}
func (s *Service) QueueRecapSummary(parent context.Context, owner, id string) error {
	_, release, e := s.admitOperation(parent)
	if e != nil {
		return e
	}
	defer release()
	disk, e := s.archiveStore()
	if e != nil {
		return e
	}
	return disk.QueueSummary(s.ctx, id, owner)
}
func (s *Service) CancelRecapSummary(parent context.Context, owner, id string) error {
	_, release, e := s.admitOperation(parent)
	if e != nil {
		return e
	}
	defer release()
	disk, e := s.archiveStore()
	if e != nil {
		return e
	}
	return disk.CancelSummary(id, owner)
}

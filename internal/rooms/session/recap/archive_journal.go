package recap

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"path/filepath"
	"sort"
	"time"
)

func (a *Archive) EnsureIndex() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.state.indexed && a.state.indexIdentity == nil {
		return nil
	}
	path, err := a.EventsPath()
	if err != nil {
		return err
	}
	f, err := os.Open(path)
	if err != nil {
		return disk(err)
	}
	defer f.Close()
	return a.ensureIndexLocked(context.Background(), f, nil)
}

func (a *Archive) ensureIndexLocked(ctx context.Context, f *os.File, project JournalProjector) error {
	s := &a.state
	if s.indexed && (s.indexIdentity == nil || journalStillCurrent(a.path, f, *s.indexIdentity)) {
		return nil
	}
	info, err := f.Stat()
	if err != nil {
		return disk(err)
	}
	a.io.eventOpens++
	a.io.indexBuilds++
	bindIdentity := s.indexIdentity != nil || (project != nil && s.metadata.Status == Stopped && info.Mode().IsRegular())
	var identity JournalIdentity
	if bindIdentity {
		identity = journalIdentity(info)
	}
	index, selected := a.selectedIndex(ctx, f, info, project)
	if !selected {
		index, err = nativeJournalIndex(f)
		if err != nil {
			return err
		}
	}
	if bindIdentity && !journalStillCurrent(a.path, f, identity) {
		return core.Error{Kind: core.Conflict, Detail: "Recap archive changed while opening"}
	}
	last, position, total := index.last, index.extent, uint64(info.Size())
	s.offsets = index.offsets
	s.journalBytes = position
	s.metadata.LastSeq = last
	s.metadata.BytesUsed = total
	s.recoveryGap = nil
	if position < total {
		s.recoveryGap = &Event{Seq: last + 1, CreatedAt: s.metadata.UpdatedAt, CaptureEpoch: s.metadata.CaptureEpoch, Payload: Gap("archive_recovery", nil, nil, fmt.Sprintf("Interrupted journal suffix (%d bytes) retained on disk; complete prior events recovered", total-position))}
		s.metadata.LastSeq++
	}
	images := filepath.Join(a.path, "images")
	if err := regular(images); err != nil {
		return err
	}
	entries, err := os.ReadDir(images)
	if err != nil {
		return disk(err)
	}
	for _, entry := range entries {
		path := filepath.Join(images, entry.Name())
		if err := regular(path); err != nil {
			return err
		}
		info, err := os.Stat(path)
		if err != nil {
			return disk(err)
		}
		s.metadata.BytesUsed += uint64(info.Size())
	}
	draft := filepath.Join(a.path, "draft.json")
	if exists(draft) {
		if err := regular(draft); err != nil {
			return err
		}
		info, err := os.Stat(draft)
		if err != nil {
			return disk(err)
		}
		s.metadata.BytesUsed += uint64(info.Size())
	}
	s.indexed = true
	s.indexIdentity = nil
	if bindIdentity {
		s.indexIdentity = &identity
	}
	return a.saveLocked()
}

func nativeJournalIndex(f *os.File) (journalIndex, error) {
	reader := bufio.NewReader(f)
	var last, position uint64
	offsets := []offset{}
	for {
		line, err := reader.ReadBytes('\n')
		if err != nil && err != io.EOF {
			return journalIndex{}, disk(err)
		}
		if len(line) == 0 {
			break
		}
		var event Event
		if e := json.Unmarshal(line, &event); e != nil {
			break
		}
		if event.Seq != last+1 || line[len(line)-1] != '\n' {
			break
		}
		if (event.Seq-1)%128 == 0 {
			offsets = append(offsets, offset{event.Seq, position})
		}
		last = event.Seq
		position += uint64(len(line))
	}
	return journalIndex{offsets: offsets, last: last, extent: position}, nil
}

// OpenExport snapshots the raw prefix and its recovery event after owner
// authorization. The returned descriptor is the exact file used to establish
// the extent; replacing its directory entry cannot change the stream.
func (s *Store) OpenExport(ctx context.Context, id, owner string, project JournalProjector) (*os.File, uint64, []byte, error) {
	a, err := s.owned(id, owner)
	if err != nil {
		return nil, 0, nil, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	path, err := a.EventsPath()
	if err != nil {
		return nil, 0, nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, nil, core.Error{Kind: core.Internal, Detail: err.Error()}
	}
	if err := a.ensureIndexLocked(ctx, f, project); err != nil {
		_ = f.Close()
		return nil, 0, nil, err
	}
	extent, tail, err := a.exportExtentLocked()
	if err != nil {
		_ = f.Close()
		return nil, 0, nil, err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		_ = f.Close()
		return nil, 0, nil, disk(err)
	}
	return f, extent, tail, nil
}

func (a *Archive) ExportExtent() (uint64, []byte, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.exportExtentLocked()
}

func (a *Archive) exportExtentLocked() (uint64, []byte, error) {
	tail := []byte{}
	if a.state.recoveryGap != nil {
		var err error
		tail, err = orderedjson.Marshal(*a.state.recoveryGap)
		if err != nil {
			return 0, nil, disk(err)
		}
		tail = append(tail, '\n')
	}
	return a.state.journalBytes, tail, nil
}
func (a *Archive) Append(epoch uint64, payload EventData) error {
	_, err := a.AppendIf(epoch, payload, func() bool { return true })
	return err
}
func (a *Archive) AppendIf(epoch uint64, payload EventData, valid func() bool) (bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	s := &a.state
	if !valid() || (payload.Kind() != "capture" && !a.Accepts(epoch)) {
		return false, nil
	}
	if payload.Kind() == "capture" {
		var fields struct {
			State State `json:"state"`
		}
		_ = json.Unmarshal(payload.raw, &fields)
		s.metadata.Status = fields.State
		s.metadata.CaptureEpoch = epoch
	}
	event := Event{Seq: s.metadata.LastSeq + 1, CreatedAt: utcNow(), CaptureEpoch: epoch, Payload: payload}
	body, err := orderedjson.Marshal(event)
	if err != nil {
		return false, disk(err)
	}
	body = append(body, '\n')
	reserve := uint64(8192)
	if payload.Kind() == "capture" {
		reserve = 0
	}
	if s.metadata.BytesUsed+uint64(len(body))+reserve > s.metadata.QuotaBytes {
		return false, core.Error{Kind: core.Conflict, Detail: "Recap reached its 512 MiB limit; capture stopped"}
	}
	path, err := a.EventsPath()
	if err != nil {
		return false, err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		return false, disk(err)
	}
	_, err = f.Write(body)
	_ = f.Close()
	if err != nil {
		return false, disk(err)
	}
	if (event.Seq-1)%128 == 0 {
		s.offsets = append(s.offsets, offset{event.Seq, s.journalBytes})
	}
	s.journalBytes += uint64(len(body))
	s.metadata.LastSeq = event.Seq
	s.metadata.BytesUsed += uint64(len(body))
	s.metadata.UpdatedAt = event.CreatedAt
	if s.metadata.LastSeq%64 == 0 || time.Since(s.persistedAt) >= time.Second || payload.Kind() == "capture" {
		if err := a.saveLocked(); err != nil {
			return false, err
		}
		s.persistedAt = time.Now()
	}
	return true, nil
}
func utcNow() string {
	return chronotime.Now().RFC3339()
}
func (a *Archive) Transition(view Capture) error {
	a.mu.Lock()
	a.state.metadata.Status = view.State
	a.state.metadata.CaptureEpoch = view.Epoch
	a.state.metadata.UpdatedAt = utcNow()
	err := a.saveLocked()
	a.mu.Unlock()
	if err != nil {
		return err
	}
	_ = a.Append(view.Epoch, CaptureEvent(view.State, view.Reason, view.StartedAt))
	return nil
}
func (a *Archive) Detail(after uint64, limit int) (Detail, error) {
	return a.detail(context.Background(), after, limit, nil, nil)
}

func (a *Archive) detail(ctx context.Context, after uint64, limit int, f *os.File, project JournalProjector) (Detail, error) {
	limit = max(1, min(limit, 1000))
	a.mu.Lock()
	if f != nil {
		if err := a.ensureIndexLocked(ctx, f, project); err != nil {
			a.mu.Unlock()
			return Detail{}, err
		}
	}
	s := &a.state
	identity := s.indexIdentity
	metadata := s.metadata.clone()
	probe := after + 1
	if after == ^uint64(0) {
		probe = after
	}
	index := sort.Search(len(s.offsets), func(i int) bool { return s.offsets[i].seq > probe })
	position := uint64(0)
	if index > 0 {
		position = s.offsets[index-1].position
	}
	extent := s.journalBytes
	var gap *Event
	if s.recoveryGap != nil {
		copy := *s.recoveryGap
		gap = &copy
	}
	a.mu.Unlock()
	if f == nil {
		path, err := a.EventsPath()
		if err != nil {
			return Detail{}, err
		}
		f, err = os.Open(path)
		if err != nil {
			return Detail{}, disk(err)
		}
		defer f.Close()
	}
	a.mu.Lock()
	a.io.eventOpens++
	a.mu.Unlock()
	if _, err := f.Seek(int64(position), io.SeekStart); err != nil {
		return Detail{}, disk(err)
	}
	length := uint64(0)
	if extent > position {
		length = extent - position
	}
	reader := bufio.NewReader(io.LimitReader(f, int64(length)))
	events := []Event{}
	for {
		line, err := reader.ReadBytes('\n')
		if err != nil && err != io.EOF {
			return Detail{}, disk(err)
		}
		if len(line) == 0 {
			break
		}
		var event Event
		if err := json.Unmarshal(bytes.TrimSuffix(line, []byte{'\n'}), &event); err != nil {
			return Detail{}, disk(err)
		}
		if event.Seq > after {
			events = append(events, event)
			if len(events) >= limit {
				break
			}
		}
	}
	if len(events) < limit && gap != nil && gap.Seq > after {
		events = append(events, *gap)
	}
	var cursor *uint64
	if len(events) > 0 && events[len(events)-1].Seq < metadata.LastSeq {
		seq := events[len(events)-1].Seq
		cursor = &seq
	}
	var draft *Draft
	draftPath := filepath.Join(a.path, "draft.json")
	if exists(draftPath) {
		if err := regular(draftPath); err != nil {
			return Detail{}, err
		}
		a.mu.Lock()
		a.io.draftReads++
		a.mu.Unlock()
		raw, err := os.ReadFile(draftPath)
		if err != nil {
			return Detail{}, disk(err)
		}
		draft = &Draft{}
		if err := json.Unmarshal(raw, draft); err != nil {
			return Detail{}, disk(err)
		}
	}
	if identity != nil && !journalStillCurrent(a.path, f, *identity) {
		return Detail{}, core.Error{Kind: core.Conflict, Detail: "Recap archive changed while opening"}
	}
	return Detail{Metadata: metadata, Events: events, NextCursor: cursor, Draft: draft}, nil
}
func (a *Archive) SummaryEvents() ([]any, error) {
	path, err := a.EventsPath()
	if err != nil {
		return nil, err
	}
	extent, tail, err := a.ExportExtent()
	if err != nil {
		return nil, err
	}
	if extent+uint64(len(tail)) > 3*1024*1024 {
		return nil, core.Error{Kind: core.Invalid, Detail: summaryLimitMessage}
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, disk(err)
	}
	raw, err := io.ReadAll(io.LimitReader(f, int64(min(extent, 3*1024*1024+1))))
	_ = f.Close()
	if err != nil {
		return nil, disk(err)
	}
	raw = append(raw, tail...)
	if len(raw) > 3*1024*1024 {
		return nil, core.Error{Kind: core.Invalid, Detail: "Archive exceeds summary limit; export selected sections"}
	}
	result := []any{}
	for _, line := range bytes.Split(raw, []byte{'\n'}) {
		if len(line) == 0 {
			continue
		}
		value, err := orderedjson.Decode(line)
		if err != nil {
			return nil, disk(err)
		}
		result = append(result, value)
	}
	return result, nil
}

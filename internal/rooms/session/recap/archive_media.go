package recap

import (
	"os"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"path/filepath"

	"github.com/google/uuid"
)

func (a *Archive) RepresentativeImages(events []any) ([]string, error) {
	dir := filepath.Join(a.path, "images")
	if err := regular(dir); err != nil {
		return nil, err
	}
	paths := []string{}
	for _, event := range events {
		object, ok := event.(*orderedjson.Object)
		if !ok {
			continue
		}
		value, _ := object.Get("payload")
		payload, ok := value.(*orderedjson.Object)
		if !ok {
			continue
		}
		kind, _ := payload.Get("type")
		if kind != "screen" {
			continue
		}
		value, _ = payload.Get("image_id")
		id, ok := value.(string)
		if !ok {
			continue
		}
		if err := validID(id); err != nil {
			return nil, err
		}
		paths = append(paths, filepath.Join(dir, id+".jpg"))
	}
	for _, path := range paths {
		if err := regular(path); err != nil {
			return nil, err
		}
	}
	return paths, nil
}
func (a *Archive) Image(id string) ([]byte, error) {
	if err := validID(id); err != nil {
		return nil, err
	}
	dir := filepath.Join(a.path, "images")
	if err := regular(dir); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, id+".jpg")
	if err := regular(path); err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, disk(err)
	}
	return raw, nil
}
func (a *Archive) PutImage(body []byte, valid func() bool) (*string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !valid() {
		return nil, nil
	}
	s := &a.state
	if s.metadata.BytesUsed+uint64(len(body))+8192 > s.metadata.QuotaBytes {
		return nil, core.Error{Kind: core.Conflict, Detail: "Recap storage limit reached"}
	}
	dir := filepath.Join(a.path, "images")
	if err := regular(dir); err != nil {
		return nil, err
	}
	id := uuid.NewString()
	if err := atomicWrite(filepath.Join(dir, id+".jpg"), body); err != nil {
		return nil, err
	}
	s.metadata.BytesUsed += uint64(len(body))
	if err := a.saveLocked(); err != nil {
		return nil, err
	}
	return &id, nil
}
func (a *Archive) DiscardImage(id string, size uint64) error {
	if err := validID(id); err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := os.Remove(filepath.Join(a.path, "images", id+".jpg")); err != nil {
		return disk(err)
	}
	a.state.metadata.BytesUsed -= min(a.state.metadata.BytesUsed, size)
	return a.saveLocked()
}
func (a *Archive) WriteDraft(draft Draft) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.draftLocked(draft)
}
func (a *Archive) draftLocked(draft Draft) error {
	body, err := orderedjson.Marshal(draft)
	if err != nil {
		return disk(err)
	}
	path := filepath.Join(a.path, "draft.json")
	var previous uint64
	if exists(path) {
		if err := regular(path); err != nil {
			return err
		}
		info, err := os.Stat(path)
		if err != nil {
			return disk(err)
		}
		previous = uint64(info.Size())
	}
	used := a.state.metadata.BytesUsed
	total := used - min(used, previous) + uint64(len(body))
	if total+8192 > a.state.metadata.QuotaBytes {
		return core.Error{Kind: core.Conflict, Detail: "Recap quota cannot fit the draft; export the transcript"}
	}
	if err := atomicWrite(path, body); err != nil {
		return err
	}
	a.state.metadata.BytesUsed = total
	return nil
}

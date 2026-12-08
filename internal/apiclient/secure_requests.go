package apiclient

import (
	"context"
	"database/sql"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/secrets"
	"otto/internal/serdejson"
	"sync"
)

// Like source KeyedLocks, live holders and queued callers share one identity.
// Completed entries are pruned on the next insertion, independently of GC.
var requestGuards sync.Map
var requestGuardsMu sync.Mutex

type requestGuardEntry struct {
	mu         sync.Mutex
	references int
}

func guardRequest(id string) func() {
	requestGuardsMu.Lock()
	value, exists := requestGuards.Load(id)
	var entry *requestGuardEntry
	if exists {
		entry = value.(*requestGuardEntry)
	}
	if entry == nil || entry.references == 0 {
		requestGuards.Range(func(key, value any) bool {
			if value.(*requestGuardEntry).references == 0 {
				requestGuards.Delete(key)
			}
			return true
		})
		entry = &requestGuardEntry{}
		requestGuards.Store(id, entry)
	}
	entry.references++
	requestGuardsMu.Unlock()
	entry.mu.Lock()
	return func() {
		entry.mu.Unlock()
		requestGuardsMu.Lock()
		entry.references--
		requestGuardsMu.Unlock()
	}
}
func loadBlobChecked(store secrets.SecretStore, ref string) (map[string]string, error) {
	if store == nil {
		return nil, core.Error{Kind: core.Internal, Detail: "secret store is unavailable"}
	}
	raw, ok, err := store.Get(ref)
	if err != nil {
		return nil, core.Error{Kind: core.Internal, Detail: "Could not read saved credentials from Keychain. Unlock it and retry without replacing credentials."}
	}
	blob := map[string]string{}
	if ok {
		var err error
		blob, err = serdejson.ParseStringMap([]byte(raw))
		if err != nil {
			return nil, core.Error{Kind: core.Internal, Detail: "Saved credentials are not a valid secret map. Repair the Keychain entry before replacing credentials."}
		}
	}
	if blob == nil {
		blob = map[string]string{}
	}
	return blob, nil
}

// SaveSecureRequest moves plaintext before SQLite sees the row. Updates retain
// omitted auth/extras and roll the blob back if the corresponding SQL fails.
func (r *Repository) SaveSecureRequest(ctx context.Context, wid, id string, in UpsertRequest, store secrets.SecretStore) (Request, error) {
	return r.SaveSecureRequestWithProvenance(ctx, wid, id, in, store, nil)
}

// RequestProvenance is source header attribution, separate from authentication
// authority. The HTTP adapter derives it after admission and role checks.
type RequestProvenance struct {
	Agent     bool
	SessionID *string
	Via       *string
}

func (r *Repository) SaveSecureRequestWithProvenance(ctx context.Context, wid, id string, in UpsertRequest, store secrets.SecretStore, provenance *RequestProvenance) (Request, error) {
	if err := ValidateExtras(in.Extras); err != nil {
		return Request{}, err
	}
	create := id == ""
	if create {
		id = core.NewID()
	}
	unlock := guardRequest(id)
	defer unlock()
	own := RequestSecretRef(id)
	previous := map[string]string{}
	var existing Request
	if !create {
		var err error
		existing, err = r.GetRequest(ctx, wid, id)
		if err != nil {
			return Request{}, err
		}
		if err = r.validateRequestCollection(ctx, wid, in.CollectionID, existing.CollectionID); err != nil {
			return Request{}, err
		}
		if in.Auth != nil {
			previous, err = loadBlobChecked(store, own)
			if err != nil {
				return Request{}, err
			}
		}
	}
	if create {
		if err := r.validateRequestCollection(ctx, wid, in.CollectionID, nil); err != nil {
			return Request{}, err
		}
	}
	if provenance != nil && provenance.Agent {
		extras := in.Extras
		if !create && extras == nil {
			extras = existing.Extras
		}
		copy := map[string]any{"v": 1}
		if object, ok := extras.(map[string]any); ok {
			copy = cloneObject(object)
		}
		copy["agent"] = map[string]any{"session_id": provenance.SessionID, "at": chronotime.Now().RFC3339()}
		in.Extras = copy
	}
	if create && in.Auth == nil {
		in.Auth = map[string]any{}
	}
	wroteBlob := false
	if create || in.Auth != nil {
		auth := in.Auth
		marked, blob, err := SplitAuthSecrets(auth, own, previous)
		if err != nil {
			return Request{}, invalid(err.Error())
		}
		if !create || len(blob) > 0 {
			if err = storeBlob(store, own, blob); err != nil {
				return Request{}, err
			}
			wroteBlob = true
		}
		in.Auth = marked
	}
	saved, err := r.saveRequest(ctx, wid, id, in, create)
	if err != nil && wroteBlob {
		if create {
			_ = store.Delete(own)
		} else if rollback := storeBlob(store, own, previous); rollback != nil {
			return Request{}, rollback
		}
	}
	return saved, err
}
func (r *Repository) DeleteRequest(ctx context.Context, wid, id string, store secrets.SecretStore) error {
	unlock := guardRequest(id)
	defer unlock()
	if _, err := r.GetRequest(ctx, wid, id); err != nil {
		return err
	}
	err := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "DELETE FROM api_requests WHERE workspace_id=? AND id=?", wid, id)
		return err
	})
	if err == nil && store != nil {
		_ = store.Delete(RequestSecretRef(id))
	}
	return err
}

// Source validates new/changed collection ownership before touching Keychain.
// saveRequest repeats its transactional check so a concurrent move cannot pass.
func (r *Repository) validateRequestCollection(ctx context.Context, wid string, incoming, existing *string) error {
	if incoming == nil || existing != nil && *existing == *incoming {
		return nil
	}
	var owner string
	if e := r.store.Reader.QueryRowContext(ctx, "SELECT workspace_id FROM api_collections WHERE id=?", *incoming).Scan(&owner); e != nil || owner != wid {
		return invalid("collection " + *incoming + " is not in this workspace")
	}
	return nil
}

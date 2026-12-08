package memory

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"log/slog"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"otto/internal/state"
	"strings"
	"sync"
	"time"
)

const DuplicateMemory = "a memory with the same content already exists in this collection and scope"

type Service struct {
	remote        *RemoteClient
	vault         *VaultWriter
	store         *state.Store
	ftsMu         sync.Mutex
	ftsState      uint8
	ftsFailed     time.Time
	accessMu      sync.Mutex
	accessQueue   chan accessUpdate
	accessContext context.Context
	accessCancel  context.CancelFunc
	accessDone    chan struct{}
	accessClosed  bool
	now           func() chronotime.Time
}

func New(store *state.Store) (*Service, error) {
	if store == nil || store.Reader == nil || store.Writer == nil {
		return nil, errors.New("memory requires actual state")
	}
	life, cancel := context.WithCancel(context.Background())
	return &Service{store: store, accessContext: life, accessCancel: cancel, accessQueue: make(chan accessUpdate, 128), now: chronotime.Now}, nil
}
func ContentHash(body string) string {
	norm := cases.Lower(language.Und).String(strings.Join(strings.Fields(body), " "))
	h := sha256.Sum256([]byte(norm))
	return hex.EncodeToString(h[:])
}
func dbError(label string, err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return core.Error{Kind: core.NotFound, Detail: label}
	}
	return core.Error{Kind: core.Internal, Detail: label + ": " + err.Error()}
}
func validVisibility(v string) error {
	if v != "" && v != "shared" && v != "private" {
		return core.Error{Kind: core.Invalid, Detail: "visibility must be shared or private"}
	}
	return nil
}

const memoryColumns = "id,workspace_id,collection,record_type,scope,story_id,kind,title,body,entities_json,tags_json,source_kind,source_ref,refs_json,confidence,salience,content_hash,active,superseded_by,version,created_by,created_at,updated_at,last_accessed_at,access_count,expires_at,visibility,state,provenance_json,forgotten_at,undo_token"

type scanner interface{ Scan(...any) error }

func scanMemory(row scanner) (Memory, error) {
	var m Memory
	var entities, tags, refs, scope string
	var confidence, salience float64
	var active int64
	err := row.Scan(&m.ID, &m.WorkspaceID, &m.Collection, &m.RecordType, &scope, &m.StoryID, &m.Kind, &m.Title, &m.Body, &entities, &tags, &m.SourceKind, &m.SourceRef, &refs, &confidence, &salience, &m.ContentHash, &active, &m.SupersededBy, &m.Version, &m.CreatedBy, &m.CreatedAt, &m.UpdatedAt, &m.LastAccessedAt, &m.AccessCount, &m.ExpiresAt, &m.Visibility, &m.State, &m.ProvenanceJSON, &m.ForgottenAt, &m.UndoToken)
	if err != nil {
		return m, err
	}
	m.Scope = Workspace
	if scope == "story" {
		m.Scope = Story
	} else if scope == "entity" {
		m.Scope = Entity
	}
	m.Confidence = float32(confidence)
	m.Salience = float32(salience)
	m.Active = active != 0
	m.Entities = []string{}
	if err = json.Unmarshal([]byte(entities), &m.Entities); err != nil || m.Entities == nil {
		m.Entities = []string{}
	}
	m.Tags = []string{}
	if err = json.Unmarshal([]byte(tags), &m.Tags); err != nil || m.Tags == nil {
		m.Tags = []string{}
	}
	m.Refs = []MemoryRef{}
	if err = json.Unmarshal([]byte(refs), &m.Refs); err != nil || m.Refs == nil {
		m.Refs = []MemoryRef{}
	}
	return m, nil
}
func (s *Service) Get(ctx context.Context, ws, id string) (Memory, error) {
	if s.remote != nil {
		return s.remote.Get(ctx, ws, id)
	}
	return s.getLocal(ctx, ws, id)
}
func (s *Service) getLocal(ctx context.Context, ws, id string) (Memory, error) {
	m, err := scanMemory(s.store.Reader.QueryRowContext(ctx, "SELECT "+memoryColumns+" FROM memories WHERE id=? AND workspace_id=?", id, ws))
	if err != nil {
		return m, dbError("memory", err)
	}
	return m, nil
}
func (s *Service) GetVisible(ctx context.Context, ws, id string, viewer *string) (Memory, error) {
	m, err := s.Get(ctx, ws, id)
	if err != nil {
		return m, err
	}
	if viewer != nil && m.Visibility != "shared" && m.CreatedBy != *viewer {
		return Memory{}, core.Error{Kind: core.NotFound, Detail: "memory"}
	}
	return m, nil
}
func (s *Service) Save(ctx context.Context, ws, by string, items []NewMemory) ([]Memory, error) {
	if s.remote != nil {
		return s.remote.Save(ctx, ws, items)
	}
	saved, err := s.SaveDetailed(ctx, ws, by, items)
	if err != nil {
		return nil, err
	}
	out := make([]Memory, 0, len(saved))
	for _, v := range saved {
		out = append(out, v.Memory)
	}
	return out, nil
}
func (s *Service) SaveDetailed(ctx context.Context, ws, by string, items []NewMemory) ([]Saved, error) {
	if s.remote != nil {
		return nil, core.Error{Kind: core.Invalid, Detail: "detailed save must run on the memory host"}
	}
	fts := s.WarmFTS(ctx)
	out := make([]Saved, 0, len(items))
	for _, v := range items {
		m, err := s.SaveOne(ctx, ws, by, v, fts)
		if err != nil {
			return nil, err
		}
		if s.vault != nil && m.Memory.Visibility == "shared" {
			if _, err := s.vault.WriteMissing(ws, &m.Memory, nil); err != nil {
				return nil, core.Error{Kind: core.Internal, Detail: "memory " + m.Memory.ID + " saved; vault export failed: " + err.Error() + "; retry the same save"}
			}
		}
		out = append(out, m)
	}
	return out, nil
}
func (s *Service) SaveOne(ctx context.Context, ws, by string, input NewMemory, fts bool) (Saved, error) {
	var out Saved
	if err := validVisibility(input.Visibility); err != nil {
		return out, err
	}
	hash := ContentHash(input.Body)
	visibility := input.Visibility
	if visibility == "" {
		visibility = "shared"
	}
	err := s.store.WithWrite(ctx, func(tx *sql.Tx) error {
		var id, priorVisibility, creator string
		var active int64
		err := tx.QueryRowContext(ctx, `SELECT id,active,visibility,created_by FROM memories WHERE workspace_id=? AND collection=? AND scope=? AND IFNULL(story_id,'')=IFNULL(?,'') AND content_hash=?`, ws, input.Collection, input.Scope, input.StoryID, hash).Scan(&id, &active, &priorVisibility, &creator)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return dbError("memory.save.find", err)
		}
		now := chronotime.Now().RFC3339()
		if err == nil {
			if priorVisibility != visibility || (priorVisibility == "private" && creator != by) {
				return core.Error{Kind: core.Conflict, Detail: DuplicateMemory}
			}
			out.Outcome = Existing
			if active == 0 {
				out.Outcome = Reactivated
				_, err = tx.ExecContext(ctx, `UPDATE memories SET active=1,superseded_by=NULL,forgotten_at=NULL,undo_token=NULL,state='accepted',version=version+1,updated_at=? WHERE id=? AND workspace_id=?`, now, id, ws)
				if err != nil {
					return dbError("memory.save.reactivate", err)
				}
			}
		} else {
			id = core.NewID()
			out.Outcome = Created
			entities := input.Entities
			if entities == nil {
				entities = []string{}
			}
			tags := input.Tags
			if tags == nil {
				tags = []string{}
			}
			refs := input.Refs
			if refs == nil {
				refs = []MemoryRef{}
			}
			eJSON, _ := orderedjson.Marshal(entities)
			tJSON, _ := orderedjson.Marshal(tags)
			rJSON, _ := orderedjson.Marshal(refs)
			confidence, salience := float32(.7), float32(.5)
			if input.Confidence != nil {
				confidence = *input.Confidence
			}
			if input.Salience != nil {
				salience = *input.Salience
			}
			_, err = tx.ExecContext(ctx, `INSERT INTO memories(id,workspace_id,collection,record_type,scope,story_id,kind,title,body,entities_json,tags_json,source_kind,source_ref,refs_json,confidence,salience,visibility,content_hash,active,version,created_by,created_at,updated_at,access_count) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,1,1,?,?,?,0)`, id, ws, input.Collection, input.RecordType, input.Scope, input.StoryID, input.Kind, input.Title, input.Body, string(eJSON), string(tJSON), input.SourceKind, input.SourceRef, string(rJSON), float64(confidence), float64(salience), visibility, hash, by, now, now)
			if err != nil {
				return dbError("memory.create", err)
			}
		}
		out.Memory, err = scanMemory(tx.QueryRowContext(ctx, "SELECT "+memoryColumns+" FROM memories WHERE id=? AND workspace_id=?", id, ws))
		if err != nil {
			return dbError("memory", err)
		}
		if out.Outcome != Existing && fts {
			putFTSGuarded(ctx, tx, out.Memory)
		}
		return nil
	})
	return out, err
}
func (s *Service) WarmFTS(ctx context.Context) bool {
	if s.remote != nil {
		return false
	}
	s.ftsMu.Lock()
	defer s.ftsMu.Unlock()
	if s.ftsState != 0 {
		return s.ftsState == 1
	}
	if !s.ftsFailed.IsZero() && time.Since(s.ftsFailed) < 30*time.Second {
		return false
	}
	ready, err := s.ensureFTS(ctx)
	if err != nil {
		s.ftsFailed = time.Now()
		slog.Warn("memory FTS probe failed; retrying later", "error", err)
		return false
	}
	if ready {
		s.ftsState = 1
	} else {
		s.ftsState = 2
	}
	return ready
}
func putFTSGuarded(ctx context.Context, tx *sql.Tx, m Memory) {
	if _, err := tx.ExecContext(ctx, "SAVEPOINT memory_fts"); err != nil {
		return
	}
	if err := putFTS(ctx, tx, m); err != nil {
		_, _ = tx.ExecContext(ctx, "ROLLBACK TO memory_fts")
		slog.Warn("memory FTS write failed; reconciled on next start", "error", err)
	}
	_, _ = tx.ExecContext(ctx, "RELEASE memory_fts")
}
func putFTS(ctx context.Context, tx *sql.Tx, m Memory) error {
	var rowID int64
	err := tx.QueryRowContext(ctx, "SELECT rid FROM memories_fts_ids WHERE mid=?", m.ID).Scan(&rowID)
	if err == nil {
		r, err := tx.ExecContext(ctx, "UPDATE memories_fts SET ws=?,title=?,body=? WHERE rowid=?", m.WorkspaceID, m.Title, m.Body, rowID)
		if err != nil {
			return err
		}
		n, err := r.RowsAffected()
		if err != nil {
			return err
		}
		if n > 0 {
			return nil
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	r, err := tx.ExecContext(ctx, "INSERT INTO memories_fts(mid,ws,title,body) VALUES(?,?,?,?)", m.ID, m.WorkspaceID, m.Title, m.Body)
	if err != nil {
		return err
	}
	rowID, err = r.LastInsertId()
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "INSERT OR REPLACE INTO memories_fts_ids(mid,rid) VALUES(?,?)", m.ID, rowID)
	return err
}

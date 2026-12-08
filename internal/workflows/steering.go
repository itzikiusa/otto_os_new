package workflows

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/keyedlocks"
	"otto/internal/textutil"
)

const (
	steeringFile     = "steering.json"
	maxSteeringNotes = 20
	maxSteeringBytes = 1024 * 1024
)

type steeringNote struct {
	Text string `json:"text"`
	By   string `json:"by"`
}

var steeringWrites keyedlocks.Locks[string]
var steeringClaims keyedlocks.Locks[string]

// Open the single stored run's private sidecar directory. Preserve the signed
// directory and file names while refusing symlinks at either directory boundary.
func openSteeringDirectory(dataDir, runID string, create bool) (*os.Root, error) {
	if runID == "" || runID == "." || runID == ".." || strings.ContainsAny(runID, "/\\") {
		return nil, fmt.Errorf("invalid steering run directory")
	}
	base, err := os.OpenRoot(dataDir)
	if err != nil {
		return nil, err
	}
	defer base.Close()
	parent, err := steeringSubdirectory(base, "workflow-context", create)
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	return steeringSubdirectory(parent, runID, create)
}

func steeringSubdirectory(parent *os.Root, name string, create bool) (*os.Root, error) {
	if create {
		if err := parent.Mkdir(name, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, err
		}
	}
	info, err := parent.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("invalid steering directory")
	}
	dir, err := parent.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	opened, err := dir.Stat(".")
	if err != nil || !os.SameFile(info, opened) {
		_ = dir.Close()
		return nil, fmt.Errorf("steering directory changed during open")
	}
	return dir, nil
}

func readSteering(dir *os.Root) ([]steeringNote, error) {
	info, err := dir.Lstat(steeringFile)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("invalid steering queue file")
	}
	file, err := dir.Open(steeringFile)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return nil, fmt.Errorf("steering queue changed during open")
	}
	raw, err := io.ReadAll(io.LimitReader(file, maxSteeringBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxSteeringBytes {
		return nil, fmt.Errorf("steering queue exceeds the file limit")
	}
	var notes []steeringNote
	if err := json.Unmarshal(raw, &notes); err != nil {
		return nil, err
	}
	return notes, nil
}

func writeSteering(dir *os.Root, notes []steeringNote) error {
	raw, err := json.Marshal(notes)
	if err != nil {
		return err
	}
	if len(raw) > maxSteeringBytes {
		return fmt.Errorf("steering queue exceeds the file limit")
	}
	tmp := steeringFile + ".tmp." + core.NewID()
	file, err := dir.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer dir.Remove(tmp)
	_, writeErr := file.Write(raw)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	return dir.Rename(tmp, steeringFile)
}

func steeringTexts(notes []steeringNote) []string {
	texts := make([]string, len(notes))
	for i, note := range notes {
		texts[i] = note.Text
	}
	return texts
}

func (s *Service) SteeringQueued(runID string) []string {
	dir, err := openSteeringDirectory(s.o.DataDir, runID, false)
	if err != nil {
		return nil
	}
	defer dir.Close()
	notes, err := readSteering(dir)
	if err != nil {
		return nil
	}
	return steeringTexts(notes)
}

func steeringIO(err error) error {
	return core.Error{Kind: core.Internal, Detail: "read or write steering notes: " + err.Error()}
}

func (s *Store) steeringAccepts(ctx context.Context, runID, workspaceID string) (bool, error) {
	var status RunStatus
	var kind string
	err := s.db.Reader.QueryRowContext(ctx, `SELECT status,
		COALESCE(CASE WHEN json_valid(hold_json) THEN json_extract(hold_json,'$.kind') END,'')
		FROM workflow_runs WHERE id=? AND workspace_id=?`, runID, workspaceID).Scan(&status, &kind)
	if err != nil {
		return false, dbError("workflow steering run", err)
	}
	return status == RunPending || status == RunRunning ||
		status == RunCanceled && kind == "paused" ||
		status == RunError && (kind == "blocked" || kind == "exhausted"), nil
}

func (s *Service) QueueSteering(ctx context.Context, run WorkflowRun, raw, by string) ([]string, error) {
	lock, err := steeringWrites.Lock(ctx, filepath.Join(s.o.DataDir, run.ID))
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	ok, err := s.o.Store.steeringAccepts(ctx, run.ID, run.WorkspaceID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, conflict("the run has finished")
	}
	note := strings.TrimSpace(raw)
	if note == "" {
		return nil, invalid("steering note cannot be empty")
	}
	if utf8.RuneCountInString(note) > 4000 {
		return nil, invalid("steering note exceeds 4000 characters")
	}
	dir, err := openSteeringDirectory(s.o.DataDir, run.ID, true)
	if err != nil {
		return nil, steeringIO(err)
	}
	defer dir.Close()
	notes, err := readSteering(dir)
	if err != nil {
		return nil, steeringIO(err)
	}
	if len(notes) >= maxSteeringNotes {
		return nil, conflict("at most 20 steering notes may wait for the next step")
	}
	notes = append(notes, steeringNote{Text: note, By: by})
	if err := writeSteering(dir, notes); err != nil {
		return nil, steeringIO(err)
	}
	return steeringTexts(notes), nil
}

type steeringClaim struct {
	key   string
	lock  *keyedlocks.Guard[string]
	dir   *os.Root
	notes []steeringNote
}

func (s *Service) claimSteering(runID string) *steeringClaim {
	key := filepath.Join(s.o.DataDir, runID)
	lock, ok := steeringClaims.TryLock(key)
	if !ok {
		return nil
	}
	dir, err := openSteeringDirectory(s.o.DataDir, runID, false)
	if err != nil {
		lock.Close()
		return nil
	}
	notes, err := readSteering(dir)
	if err != nil || len(notes) == 0 {
		_ = dir.Close()
		lock.Close()
		return nil
	}
	return &steeringClaim{key: key, lock: lock, dir: dir, notes: notes}
}

func (c *steeringClaim) close() {
	_ = c.dir.Close()
	c.lock.Close()
}

func (c *steeringClaim) section() string {
	names := make([]string, 0, len(c.notes))
	for _, note := range c.notes {
		if !slices.Contains(names, note.By) {
			names = append(names, note.By)
		}
	}
	var text strings.Builder
	fmt.Fprintf(&text, "\n\n[steering]\nNotes from %s while this run was going (newest last):\n", strings.Join(names, ", "))
	for i, note := range c.notes {
		fmt.Fprintf(&text, "%d. %s\n", i+1, note.Text)
	}
	return text.String()
}

// Only a successful joined turn in a still-running run may acknowledge its
// claim. A concurrent append stays in the queue behind the exact claimed prefix.
func (c *steeringClaim) acknowledge(ctx context.Context, store *Store, runID string) error {
	lock, err := steeringWrites.Lock(ctx, c.key)
	if err != nil {
		return err
	}
	defer lock.Close()
	status, _, err := store.RunStatus(ctx, runID)
	if err != nil {
		return err
	}
	if status == nil || *status != RunRunning || ctx.Err() != nil {
		return conflict("the run is no longer accepting steering delivery")
	}
	notes, err := readSteering(c.dir)
	if err != nil {
		return err
	}
	n := len(c.notes)
	if len(notes) < n || !slices.Equal(notes[:n], c.notes) {
		return conflict("steering queue changed while delivering notes")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return writeSteering(c.dir, notes[n:])
}

func (c *steeringClaim) record(node *NodeRunState) {
	for _, n := range c.notes {
		node.HumanLog = append(node.HumanLog, HumanEntry{
			Kind: "steer", Text: textutil.ClipBytesOnCharBoundary(n.Text, 2048), By: n.By, At: chronotime.Now(),
		})
	}
	var current *uint32
	for _, entry := range node.HumanLog {
		if entry.Kind == "verify" && entry.Iteration != nil && (current == nil || *entry.Iteration > *current) {
			current = entry.Iteration
		}
	}
	for len(node.HumanLog) > 20 {
		i := slices.IndexFunc(node.HumanLog, func(entry HumanEntry) bool {
			return entry.Kind != "verify" || !sameSteeringIteration(entry.Iteration, current)
		})
		node.HumanLog = slices.Delete(node.HumanLog, max(i, 0), max(i, 0)+1)
	}
}

func sameSteeringIteration(a, b *uint32) bool {
	return a == b || a != nil && b != nil && *a == *b
}

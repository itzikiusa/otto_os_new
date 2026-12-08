package sessionmanager

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"otto/internal/pty"
	"otto/internal/sessionmodel"
)

// Owned by exactly one PTY generation. Manager.mu protects probe fields;
// captureMu serializes claimed-ID selection and persistence across sessions.
type providerCapture struct {
	spawnSeq uint64
	cwd      string
	first    time.Time
	raw      []byte
	active   bool
}

func (m *Manager) writeCapturePTY(ctx context.Context, id string, h *pty.Handle, data []byte, auth *pty.InputAuthorization) error {
	m.mu.Lock()
	if s := m.sessions[id]; s != nil && s.handle == h && s.capture != nil && s.capture.spawnSeq == h.SpawnSeq() {
		probe := s.capture
		if probe.first.IsZero() {
			probe.first = time.Now()
		}
		room := 4096 - len(probe.raw)
		if room > len(data) {
			room = len(data)
		}
		if room > 0 {
			probe.raw = append(probe.raw, data[:room]...)
		}
	}
	m.mu.Unlock()
	return h.WriteAsyncAuthorized(ctx, data, InputWriteTimeout, auth)
}

func (m *Manager) startProviderCapture(row sessionmodel.Session, h *pty.Handle, s *sessionState) {
	m.cancelProviderCapture(row.ID)
	if row.Kind != sessionmodel.Agent || row.ProviderSessionID != nil || !m.providers.CapturesSessionID(row.Provider) {
		return
	}
	if row.Provider != "codex" && row.Provider != "agy" {
		return
	}
	cwd, err := filepath.EvalSymlinks(row.CWD)
	if err != nil {
		cwd = row.CWD
	}
	probe := &providerCapture{spawnSeq: h.SpawnSeq(), cwd: cwd, active: true}
	ctx, cancel := context.WithCancel(context.Background())
	m.mu.Lock()
	if m.captureClosed {
		m.mu.Unlock()
		cancel()
		return
	}
	if prior := s.capture; prior != nil {
		if stop := m.captureJobs[prior]; stop != nil {
			stop()
		}
	}
	if m.captureJobs == nil {
		m.captureJobs = map[*providerCapture]context.CancelFunc{}
	}
	s.capture = probe
	m.captureJobs[probe] = cancel
	m.captureTasks.Add(1)
	m.mu.Unlock()
	roots := m.TranscriptRootsFor(row)
	codexRoots := roots.CodexDirs()
	agyRoot := filepath.Join(m.options.Home, ".gemini", "antigravity-cli")
	go func() {
		defer m.captureTasks.Done()
		defer cancel()
		defer func() { m.mu.Lock(); probe.active = false; delete(m.captureJobs, probe); m.mu.Unlock() }()
		start := time.Now()
		pause := 500 * time.Millisecond
		for {
			timer := time.NewTimer(pause)
			select {
			case <-timer.C:
			case <-ctx.Done():
				timer.Stop()
				return
			}
			m.mu.Lock()
			owned := m.sessions[row.ID] == s && s.capture == probe
			first := probe.first
			raw := append([]byte(nil), probe.raw...)
			contenders := 0
			for _, other := range m.sessions {
				if other.capture != nil && other.capture.active && other.capture.cwd == cwd {
					contenders++
				}
			}
			m.mu.Unlock()
			if !owned {
				return
			}
			if first.IsZero() {
				if time.Since(start) > ManualIdleSuspend {
					return
				}
				continue
			}
			age := time.Since(first)
			if age > 180*time.Second {
				return
			}
			switch {
			case age < 10*time.Second:
				pause = time.Second
			case age < 60*time.Second:
				pause = 2 * time.Second
			default:
				pause = 5 * time.Second
			}
			if s.lifecycle.lockContext(ctx) != nil {
				return
			}
			// Discovery is generation-owned but does not hold the shared claim lock.
			// Every candidate is rechecked against durable claims before selection.
			var candidates []captureCandidate
			var text *string
			floor := first.Add(-2 * time.Second)
			if row.Provider == "codex" && len(codexRoots) > 0 {
				if contenders > 1 {
					v := normalizeCaptureInput(raw)
					text = &v
				}
				candidates = collectCaptureRolloutsContext(ctx, codexRoots[0], cwd, floor)
			} else if row.Provider == "agy" {
				if sid := pickAgyCaptureContext(ctx, agyRoot, cwd, floor, nil); sid != "" {
					candidates = []captureCandidate{{sid: sid}}
				}
			}
			m.captureMu.Lock()
			m.mu.Lock()
			owned = m.sessions[row.ID] == s && s.capture == probe
			m.mu.Unlock()
			if !owned || ctx.Err() != nil {
				m.captureMu.Unlock()
				s.lifecycle.Unlock()
				return
			}
			current, err := m.repo.Get(ctx, row.ID)
			if err != nil || current.ProviderSessionID != nil {
				m.captureMu.Unlock()
				s.lifecycle.Unlock()
				return
			}
			claimed, err := m.claimedCaptureCandidates(ctx, candidates)
			if err != nil {
				m.captureMu.Unlock()
				s.lifecycle.Unlock()
				continue
			}
			sid, path := selectCaptureCandidate(candidates, claimed, text)
			captured := false
			if sid != "" && ctx.Err() == nil {
				if m.repo.SetProviderSession(ctx, row.ID, sid) == nil {
					if path != "" {
						_ = m.repo.SetTranscriptPath(ctx, row.ID, path)
					}
					captured = true
				}
			}
			m.captureMu.Unlock()
			s.lifecycle.Unlock()
			if captured {
				m.mu.Lock()
				if s.capture == probe {
					s.capture = nil
				}
				m.mu.Unlock()
				return
			}
		}
	}()
}

func normalizeCaptureInput(data []byte) string {
	out := []rune{}
	for i := 0; i < len(data) && len(out) < 512; {
		b := data[i]
		switch {
		case b == 27:
			i++
			if i < len(data) && data[i] == '[' {
				i++
				for i < len(data) && (data[i] < 0x40 || data[i] > 0x7e) {
					i++
				}
			}
			i++
		case b == 8 || b == 127:
			if len(out) > 0 {
				out = out[:len(out)-1]
			}
			i++
		case b == '\r' || b == '\n' || b == '\t':
			out = append(out, ' ')
			i++
		case b < 32:
			i++
		default:
			r, n := utf8.DecodeRune(data[i:])
			if r != utf8.RuneError || n > 1 {
				out = append(out, r)
			}
			i += n
		}
	}
	return strings.Join(strings.Fields(string(out)), " ")
}

type captureCandidate struct {
	sid, path string
	mtime     time.Time
	message   *string
}

func pickCaptureRollout(root, cwd string, floor time.Time, claimed map[string]bool, probe *string) (string, string) {
	return pickCaptureRolloutContext(context.Background(), root, cwd, floor, claimed, probe)
}
func pickCaptureRolloutContext(ctx context.Context, root, cwd string, floor time.Time, claimed map[string]bool, probe *string) (string, string) {
	return selectCaptureCandidate(collectCaptureRolloutsContext(ctx, root, cwd, floor), claimed, probe)
}

// The complete filesystem pass retains the original depth, modification-time,
// parser-budget and provider-authority checks. Historical enumeration remains
// O(files); it deliberately uses no stale directory-mtime cache or history cap.
func collectCaptureRolloutsContext(ctx context.Context, root, cwd string, floor time.Time) []captureCandidate {
	candidates := []captureCandidate{}
	var walk func(string, int)
	walk = func(dir string, depth int) {
		if depth > 5 || ctx.Err() != nil {
			return
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, entry := range entries {
			if ctx.Err() != nil {
				return
			}
			path := filepath.Join(dir, entry.Name())
			if entry.IsDir() {
				walk(path, depth+1)
				continue
			}
			if filepath.Ext(path) != ".jsonl" {
				continue
			}
			info, err := entry.Info()
			if err != nil || info.ModTime().Before(floor) {
				continue
			}
			candidate, ok := readCaptureRolloutContext(ctx, path, cwd)
			if !ok {
				continue
			}
			candidate.mtime = info.ModTime()
			candidates = append(candidates, candidate)
		}
	}
	walk(root, 0)
	return candidates
}

// Claim filtering precedes ambiguity and prompt matching. The manager calls
// this only while holding captureMu after its candidate-scoped durable lookup.
func selectCaptureCandidate(candidates []captureCandidate, claimed map[string]bool, probe *string) (string, string) {
	available := candidates[:0]
	for _, candidate := range candidates {
		if !claimed[candidate.sid] {
			available = append(available, candidate)
		}
	}
	candidates = available
	if probe == nil || len([]rune(*probe)) < 16 {
		if len(candidates) == 1 {
			return candidates[0].sid, candidates[0].path
		}
		return "", ""
	}
	confirmed := []captureCandidate{}
	unknown := []captureCandidate{}
	a := []rune(*probe)
	if len(a) > 120 {
		a = a[:120]
	}
	for _, c := range candidates {
		if c.message == nil {
			unknown = append(unknown, c)
			continue
		}
		b := []rune(normalizeCaptureInput([]byte(*c.message)))
		if len(b) > 120 {
			b = b[:120]
		}
		n := len(a)
		if len(b) < n {
			n = len(b)
		}
		if n >= 16 && string(a[:n]) == string(b[:n]) {
			confirmed = append(confirmed, c)
		}
	}
	sort.SliceStable(confirmed, func(i, j int) bool { return confirmed[i].mtime.Before(confirmed[j].mtime) })
	if len(confirmed) > 0 {
		return confirmed[0].sid, confirmed[0].path
	}
	if len(unknown) == 1 {
		return unknown[0].sid, unknown[0].path
	}
	return "", ""
}

func readCaptureRollout(path, cwd string) (captureCandidate, bool) {
	return readCaptureRolloutContext(context.Background(), path, cwd)
}
func readCaptureRolloutContext(ctx context.Context, path, cwd string) (captureCandidate, bool) {
	f, err := openCaptureRegular(ctx, path)
	if err != nil {
		return captureCandidate{}, false
	}
	defer f.Close()
	budget := &io.LimitedReader{R: captureContextReader{ctx: ctx, reader: f}, N: 4 * 1024 * 1024}
	scanner := bufio.NewScanner(budget)
	scanner.Buffer(make([]byte, 4096), 4*1024*1024)
	if ctx.Err() != nil || !scanner.Scan() {
		return captureCandidate{}, false
	}
	var header struct {
		Type    string `json:"type"`
		Payload struct {
			CWD          string `json:"cwd"`
			Originator   string `json:"originator"`
			ThreadSource string `json:"thread_source"`
			SessionID    string `json:"session_id"`
		} `json:"payload"`
	}
	if json.Unmarshal(scanner.Bytes(), &header) != nil || header.Type != "session_meta" || header.Payload.CWD != cwd || header.Payload.Originator != "codex-tui" || header.Payload.ThreadSource != "user" || header.Payload.SessionID == "" {
		return captureCandidate{}, false
	}
	c := captureCandidate{sid: header.Payload.SessionID, path: path}
	for n := 1; n < 200 && ctx.Err() == nil && scanner.Scan(); n++ {
		var item struct {
			Payload *struct {
				Type    string  `json:"type"`
				Message *string `json:"message"`
			} `json:"payload"`
		}
		if json.Unmarshal(scanner.Bytes(), &item) != nil {
			continue
		}
		if item.Payload == nil {
			break
		}
		if item.Payload.Type == "user_message" {
			c.message = item.Payload.Message
			break
		}
	}
	// A truncated frame is not evidence that the first user message is absent.
	// In the contention path that would activate sole-unknown fallback and claim
	// another session's conversation. Only a complete bounded read is eligible.
	if ctx.Err() != nil || scanner.Err() != nil || budget.N == 0 {
		return captureCandidate{}, false
	}
	return c, true
}

func pickAgyCapture(root, cwd string, floor time.Time, claimed map[string]bool) string {
	return pickAgyCaptureContext(context.Background(), root, cwd, floor, claimed)
}
func pickAgyCaptureContext(ctx context.Context, root, cwd string, floor time.Time, claimed map[string]bool) string {
	f, err := openCaptureRegular(ctx, filepath.Join(root, "cache", "last_conversations.json"))
	if err != nil {
		return ""
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(captureContextReader{ctx: ctx, reader: f}, 4*1024*1024))
	if err != nil || ctx.Err() != nil {
		return ""
	}
	var entries map[string]json.RawMessage
	if json.Unmarshal(raw, &entries) != nil {
		return ""
	}
	var sid string
	if json.Unmarshal(entries[cwd], &sid) != nil || claimed[sid] {
		return ""
	}
	for _, ext := range []string{"db", "pb"} {
		info, err := os.Stat(filepath.Join(root, "conversations", sid+"."+ext))
		if err == nil && !info.ModTime().Before(floor) {
			return sid
		}
	}
	return ""
}

type captureContextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r captureContextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(p)
}

// Natural process exit does not end discovery: a CLI can flush and quit before
// the first scan. Replacement/removal revoke its generation explicitly.
func (m *Manager) cancelProviderCapture(id string) {
	m.mu.Lock()
	if s := m.sessions[id]; s != nil && s.capture != nil {
		if cancel := m.captureJobs[s.capture]; cancel != nil {
			cancel()
		}
		s.capture.raw = nil
		s.capture = nil
	}
	m.mu.Unlock()
}

// Closed admission and WaitGroup.Add share Manager.mu; accepted jobs positively
// join before permanent owner teardown can release the borrowed repository.
func (m *Manager) closeProviderCaptures() {
	m.mu.Lock()
	m.captureClosed = true
	for _, cancel := range m.captureJobs {
		cancel()
	}
	for _, s := range m.sessions {
		if s.capture != nil {
			s.capture.raw = nil
			s.capture = nil
		}
	}
	m.mu.Unlock()
	m.captureTasks.Wait()
}

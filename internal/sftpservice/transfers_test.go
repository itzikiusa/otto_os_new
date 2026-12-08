package sftpservice

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"otto/internal/connectionsrepo"
	"otto/internal/sftpruntime"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

type transferWire struct {
	ID, Direction, LocalPath, RemotePath, Status string
	Bytes                                        uint64
	TotalBytes                                   *uint64
	ElapsedSecs                                  uint64
	Error                                        *string
}

func transferOf(t *testing.T, raw []byte) Transfer {
	t.Helper()
	var v Transfer
	if e := json.Unmarshal(raw, &v); e != nil {
		t.Fatal(e, string(raw))
	}
	return v
}
func waitTransfer(t *testing.T, f *fixture, id, status string) Transfer {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		w := req(t, f, "GET", "transfers", "")
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
		var list []Transfer
		if e := json.Unmarshal(w.Body.Bytes(), &list); e != nil {
			t.Fatal(e)
		}
		for _, v := range list {
			if v.ID == id && v.Status == status {
				return v
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("transfer did not reach", status)
	return Transfer{}
}

var quoted = regexp.MustCompile(`"([^"\\]*)"`)

func memoryRemote(f *fixture) *sync.Map {
	remote := &sync.Map{}
	f.runner.fn = func(ctx context.Context, c sftpruntime.Command) (sftpruntime.Output, error) {
		batch := string(c.Input)
		m := quoted.FindAllStringSubmatch(batch, -1)
		arg := func(i int) string {
			if i >= len(m) {
				return ""
			}
			return m[i][1]
		}
		switch {
		case strings.HasPrefix(batch, "get "):
			v, ok := remote.Load(arg(0))
			if !ok {
				return sftpruntime.Output{ExitCode: 1, Stderr: []byte("No such file")}, nil
			}
			return sftpruntime.Output{}, os.WriteFile(arg(1), v.([]byte), 0600)
		case strings.HasPrefix(batch, "put "):
			v, e := os.ReadFile(arg(0))
			if e == nil {
				remote.Store(arg(1), v)
			}
			return sftpruntime.Output{}, e
		case strings.HasPrefix(batch, "rename "):
			v, ok := remote.LoadAndDelete(arg(0))
			if !ok {
				return sftpruntime.Output{ExitCode: 1, Stderr: []byte("No such file")}, nil
			}
			remote.Store(arg(1), v)
		case strings.HasPrefix(batch, "rm "):
			remote.Delete(arg(0))
		case strings.HasPrefix(batch, "@ls "):
			v, ok := remote.Load(arg(0))
			if !ok {
				return sftpruntime.Output{ExitCode: 1, Stderr: []byte("No such file")}, nil
			}
			return sftpruntime.Output{Stdout: []byte(fmt.Sprintf("-rw-r--r-- 1 1 1 %d Jan 2 12:00 %s\n", len(v.([]byte)), arg(0)))}, nil
		}
		return sftpruntime.Output{}, nil
	}
	return remote
}
func TestSourceTransferStagesPublishesAndScopes(t *testing.T) {
	f := setup(t)
	remote := memoryRemote(f)
	remote.Store("/remote", []byte("exact content"))
	local := filepath.Join(f.tmp, "new", "out")
	body, _ := json.Marshal(map[string]any{"direction": "download", "local_path": local, "remote_path": "/remote"})
	w := req(t, f, "POST", "transfers", string(body))
	if w.Code != 202 {
		t.Fatal(w.Code, w.Body.String())
	}
	initial := transferOf(t, w.Body.Bytes())
	if initial.Status != "running" || initial.TotalBytes != nil {
		t.Fatal(initial)
	}
	v := waitTransfer(t, f, initial.ID, "completed")
	raw, e := os.ReadFile(local)
	if e != nil || string(raw) != "exact content" || v.Bytes != 13 || v.TotalBytes == nil || *v.TotalBytes != 13 {
		t.Fatal(string(raw), v, e)
	}
	matches, _ := filepath.Glob(filepath.Join(f.tmp, "new", ".otto-transfer-*.part"))
	if len(matches) != 0 {
		t.Fatal(matches)
	}
	w = req(t, f, "POST", "transfers", string(body))
	if w.Code != 409 {
		t.Fatal(w.Code, w.Body.String())
	}
	body, _ = json.Marshal(map[string]any{"direction": "upload", "local_path": local, "remote_path": "/dest"})
	w = req(t, f, "POST", "transfers", string(body))
	if w.Code != 202 {
		t.Fatal(w.Code, w.Body.String())
	}
	id := transferOf(t, w.Body.Bytes()).ID
	v = waitTransfer(t, f, id, "completed")
	data, ok := remote.Load("/dest")
	if !ok || string(data.([]byte)) != "exact content" || v.Bytes != 13 {
		t.Fatal(data, v)
	}
	remote.Range(func(k, v any) bool {
		if strings.Contains(k.(string), ".otto-transfer-") {
			t.Error("remote stage retained", k)
		}
		return true
	})
	other := f.a
	other.EffectiveUser.ID = "other"
	f.a = other
	w = req(t, f, "GET", "transfers", "")
	if w.Code != 200 || w.Body.String() != "[]" {
		t.Fatal(w.Code, w.Body.String())
	}
	w = req(t, f, "POST", "transfers/"+id+"/cancel", "")
	if w.Code != 404 {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestSourceTransferCancellationPublicationCommitPoint(t *testing.T) {
	f := setup(t)
	remote := memoryRemote(f)
	base := f.runner.fn
	entered := make(chan struct{})
	release := make(chan struct{})
	f.runner.fn = func(ctx context.Context, c sftpruntime.Command) (sftpruntime.Output, error) {
		if strings.HasPrefix(string(c.Input), "rename ") {
			close(entered)
			<-release
		}
		return base(ctx, c)
	}
	local := filepath.Join(f.tmp, "source")
	os.WriteFile(local, []byte("content"), 0600)
	body, _ := json.Marshal(map[string]any{"direction": "upload", "local_path": local, "remote_path": "/dest"})
	w := req(t, f, "POST", "transfers", string(body))
	if w.Code != 202 {
		t.Fatal(w.Code, w.Body.String())
	}
	id := transferOf(t, w.Body.Bytes()).ID
	<-entered
	w = req(t, f, "POST", "transfers/"+id+"/cancel", "")
	if w.Code != 204 {
		close(release)
		t.Fatal(w.Code, w.Body.String())
	}
	close(release)
	v := waitTransfer(t, f, id, "completed")
	if v.Error != nil {
		t.Fatal(v)
	}
	if _, ok := remote.Load("/dest"); !ok {
		t.Fatal("publication lost")
	}
}
func TestSourceTransferCancelJoinsAndCleansOnlyOwnPartial(t *testing.T) {
	f := setup(t)
	remote := memoryRemote(f)
	base := f.runner.fn
	entered := make(chan struct{})
	joined := make(chan struct{})
	remote.Store("/keep", []byte("keep"))
	f.runner.fn = func(ctx context.Context, c sftpruntime.Command) (sftpruntime.Output, error) {
		if strings.HasPrefix(string(c.Input), "put ") {
			close(entered)
			<-ctx.Done()
			close(joined)
			return sftpruntime.Output{}, ctx.Err()
		}
		return base(ctx, c)
	}
	local := filepath.Join(f.tmp, "source")
	os.WriteFile(local, []byte("content"), 0600)
	body, _ := json.Marshal(map[string]any{"direction": "upload", "local_path": local, "remote_path": "/dest"})
	w := req(t, f, "POST", "transfers", string(body))
	if w.Code != 202 {
		t.Fatal(w.Code, w.Body.String())
	}
	id := transferOf(t, w.Body.Bytes()).ID
	<-entered
	w = req(t, f, "POST", "transfers/"+id+"/cancel", "")
	if w.Code != 204 {
		t.Fatal(w.Code, w.Body.String())
	}
	v := waitTransfer(t, f, id, "cancelled")
	select {
	case <-joined:
	default:
		t.Fatal("terminal before operation joined")
	}
	if v.Error == nil || !strings.Contains(*v.Error, "transfer cancelled") {
		t.Fatal(v)
	}
	if _, ok := remote.Load("/keep"); !ok {
		t.Fatal("unowned file removed")
	}
}
func TestSourceTransferValidationAndProgressProbeSchedule(t *testing.T) {
	f := setup(t)
	for _, body := range []string{`{"direction":"x","local_path":"a","remote_path":"b"}`, `{"direction":"upload","local_path":" ","remote_path":"b"}`, `{"direction":"upload","local_path":"a","remote_path":"b","timeout_secs":0}`, `{"direction":"upload","local_path":"a","remote_path":"b","timeout_secs":601}`} {
		w := req(t, f, "POST", "transfers", body)
		if w.Code != 400 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	w := req(t, f, "POST", "transfers", `{"direction":"upload","local_path":"a","remote_path":"b","timeout_secs":1.0}`)
	if w.Code != 422 {
		t.Fatal(w.Code, w.Body.String())
	}
	now := time.Now()
	p := newProbeSchedule(now)
	if !p.ready(now) {
		t.Fatal("initial probe delayed")
	}
	for _, seconds := range []int{2, 4, 8, 8} {
		p.record(now, false)
		if p.ready(now.Add(time.Duration(seconds-1)*time.Second)) || !p.ready(now.Add(time.Duration(seconds)*time.Second)) {
			t.Fatal(seconds)
		}
		now = now.Add(time.Duration(seconds) * time.Second)
	}
	p.record(now, true)
	if !p.ready(now.Add(time.Second)) {
		t.Fatal("success did not reset")
	}
}

func waitPrivate(t *testing.T, f *fixture, id string, predicate func(Transfer) bool) Transfer {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		f.s.jobsMu.Lock()
		j := f.s.jobs[id]
		var v Transfer
		if j != nil {
			v = j.snapshot
		}
		f.s.jobsMu.Unlock()
		if j != nil && predicate(v) {
			return v
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("private transfer condition not reached", id)
	return Transfer{}
}
func TestSourceTransferRunningProgressRevocationTimeoutAndSettings(t *testing.T) {
	for _, mode := range []string{"disabled", "settings", "timeout"} {
		t.Run(mode, func(t *testing.T) {
			f := setup(t)
			remote := memoryRemote(f)
			base := f.runner.fn
			entered := make(chan struct{})
			joined := make(chan struct{})
			f.runner.fn = func(ctx context.Context, c sftpruntime.Command) (sftpruntime.Output, error) {
				batch := string(c.Input)
				if strings.HasPrefix(batch, "put ") {
					m := quoted.FindAllStringSubmatch(batch, -1)
					remote.Store(m[1][1], []byte("partial"))
					close(entered)
					<-ctx.Done()
					close(joined)
					return sftpruntime.Output{}, ctx.Err()
				}
				if strings.HasPrefix(batch, "@ls ") {
					<-entered
				}
				return base(ctx, c)
			}
			local := filepath.Join(f.tmp, "source")
			os.WriteFile(local, []byte("complete content"), 0600)
			timeout := uint64(10)
			if mode == "timeout" {
				timeout = 1
			}
			body, _ := json.Marshal(map[string]any{"direction": "upload", "local_path": local, "remote_path": "/dir/dest", "timeout_secs": timeout})
			w := req(t, f, "POST", "transfers", string(body))
			if w.Code != 202 {
				t.Fatal(w.Code, w.Body.String())
			}
			id := transferOf(t, w.Body.Bytes()).ID
			progress := waitPrivate(t, f, id, func(v Transfer) bool { return v.Status == "running" && v.Bytes > 0 })
			if progress.Bytes >= 16 {
				t.Fatal("not partial", progress)
			}
			if _, ok := remote.Load("/dir/dest"); ok {
				t.Fatal("early publication")
			}
			if mode == "disabled" {
				if _, e := f.db.Writer.Exec("UPDATE users SET disabled=1 WHERE id='root'"); e != nil {
					t.Fatal(e)
				}
			}
			if mode == "settings" {
				params := json.RawMessage(`{"host":"changed"}`)
				if _, e := f.repo.Update(context.Background(), f.c.ID, connectionsrepo.Update{Params: &params}); e != nil {
					t.Fatal(e)
				}
			}
			terminal := waitPrivate(t, f, id, func(v Transfer) bool { return !active(v.Status) })
			want := "failed"
			if mode == "timeout" {
				want = "timed_out"
			}
			if terminal.Status != want {
				t.Fatal(terminal)
			}
			select {
			case <-joined:
			default:
				t.Fatal("terminal before join")
			}
			if e := f.s.Close(context.Background()); e != nil {
				t.Fatal(e)
			}
			remote.Range(func(k, v any) bool {
				if strings.Contains(k.(string), ".otto-transfer-") {
					t.Error("owned partial retained", k)
				}
				return true
			})
			f.runner.mu.Lock()
			defer f.runner.mu.Unlock()
			for _, c := range f.runner.calls {
				if strings.HasPrefix(string(c.Input), "@ls ") && !strings.Contains(string(c.Input), "/dir/.otto-transfer-") {
					t.Error("probed non-staging path", string(c.Input))
				}
			}
		})
	}
}
func TestSourceTransferOutcomeUnknownAndExclusivePublication(t *testing.T) {
	for _, mode := range []string{"remote-unknown", "local-race"} {
		t.Run(mode, func(t *testing.T) {
			f := setup(t)
			remote := memoryRemote(f)
			base := f.runner.fn
			local := filepath.Join(f.tmp, "source")
			os.WriteFile(local, []byte("source"), 0600)
			direction := "upload"
			if mode == "local-race" {
				os.Remove(local)
				direction = "download"
				remote.Store("/remote", []byte("new"))
			}
			f.runner.fn = func(ctx context.Context, c sftpruntime.Command) (sftpruntime.Output, error) {
				batch := string(c.Input)
				if strings.HasPrefix(batch, "rename ") {
					return sftpruntime.Output{ExitCode: 1, Stderr: []byte("connection lost")}, nil
				}
				out, e := base(ctx, c)
				if strings.HasPrefix(batch, "get ") {
					os.WriteFile(local, []byte("must survive"), 0600)
				}
				return out, e
			}
			body, _ := json.Marshal(map[string]any{"direction": direction, "local_path": local, "remote_path": "/remote"})
			w := req(t, f, "POST", "transfers", string(body))
			if w.Code != 202 {
				t.Fatal(w.Code, w.Body.String())
			}
			id := transferOf(t, w.Body.Bytes()).ID
			want := "outcome_unknown"
			if mode == "local-race" {
				want = "failed"
			}
			v := waitTransfer(t, f, id, want)
			if v.Error == nil {
				t.Fatal(v)
			}
			if mode == "remote-unknown" && !strings.Contains(*v.Error, "could not confirm remote publication") {
				t.Fatal(v)
			}
			if mode == "local-race" {
				raw, _ := os.ReadFile(local)
				if string(raw) != "must survive" {
					t.Fatal(string(raw))
				}
			}
		})
	}
}
func TestSourceRegistryBoundedTerminalEvictionAndScopedCancellation(t *testing.T) {
	f := setup(t)
	for i := 0; i < 128; i++ {
		if _, e := f.s.insertTransfer("a", "c", Transfer{ID: fmt.Sprint(i), Status: "running"}); e != nil {
			t.Fatal(e)
		}
	}
	if _, e := f.s.insertTransfer("a", "c", Transfer{ID: "overflow", Status: "running"}); e == nil {
		t.Fatal("active cap ignored")
	}
	f.s.jobsMu.Lock()
	f.s.jobs["0"].snapshot.Status = "completed"
	f.s.jobs["0"].touched = time.Now().Add(-time.Hour)
	f.s.jobs["1"].touched = time.Now().Add(-time.Hour)
	f.s.jobsMu.Unlock()
	j, e := f.s.insertTransfer("a", "c", Transfer{ID: "overflow", Status: "running"})
	if e != nil {
		t.Fatal(e)
	}
	f.s.jobsMu.Lock()
	_, old := f.s.jobs["0"]
	_, activeOld := f.s.jobs["1"]
	f.s.jobsMu.Unlock()
	if old || !activeOld {
		t.Fatal(old, activeOld)
	}
	for _, args := range [][3]string{{"b", "c", "overflow"}, {"a", "d", "overflow"}, {"a", "c", "none"}} {
		if e = f.s.cancelTransfer(args[0], args[1], args[2]); e == nil {
			t.Fatal(args)
		}
	}
	if e = f.s.cancelTransfer("a", "c", "overflow"); e != nil || !j.cancelled.Load() {
		t.Fatal(e)
	}
	f.s.jobsMu.Lock()
	j.snapshot.Status = "finalizing"
	j.cancelled.Store(false)
	f.s.jobsMu.Unlock()
	if e = f.s.cancelTransfer("a", "c", "overflow"); e != nil || j.cancelled.Load() {
		t.Fatal("cancelled commitpoint", e)
	}
}

func TestSourceTransferParameterValueEqualityRetainsNumberKinds(t *testing.T) {
	f := setup(t)
	initial := json.RawMessage(`{"host":"fixture","ratio":1.0}`)
	c, e := f.repo.Update(context.Background(), f.c.ID, connectionsrepo.Update{Params: &initial})
	if e != nil {
		t.Fatal(e)
	}
	equivalent := json.RawMessage(`{"ratio":1e0,"host":"fixture"}`)
	if _, e = f.repo.Update(context.Background(), f.c.ID, connectionsrepo.Update{Params: &equivalent}); e != nil {
		t.Fatal(e)
	}
	if e = f.s.authorizeTransfer(context.Background(), f.a, c, "sftp_write"); e != nil {
		t.Fatal("equivalent source Value rejected", e)
	}
	different := json.RawMessage(`{"ratio":1,"host":"fixture"}`)
	if _, e = f.repo.Update(context.Background(), f.c.ID, connectionsrepo.Update{Params: &different}); e != nil {
		t.Fatal(e)
	}
	if e = f.s.authorizeTransfer(context.Background(), f.a, c, "sftp_write"); e == nil {
		t.Fatal("integer/float source Value kinds collapsed")
	}
}

func TestSourceServiceCloseJoinsAcceptedTransfer(t *testing.T) {
	f := setup(t)
	entered := make(chan struct{})
	joined := make(chan struct{})
	f.runner.fn = func(ctx context.Context, c sftpruntime.Command) (sftpruntime.Output, error) {
		if strings.HasPrefix(string(c.Input), "put ") {
			close(entered)
			<-ctx.Done()
			close(joined)
			return sftpruntime.Output{}, ctx.Err()
		}
		return sftpruntime.Output{}, nil
	}
	local := filepath.Join(f.tmp, "source")
	os.WriteFile(local, []byte("source"), 0600)
	body, _ := json.Marshal(map[string]any{"direction": "upload", "local_path": local, "remote_path": "/dest"})
	w := req(t, f, "POST", "transfers", string(body))
	if w.Code != 202 {
		t.Fatal(w.Code, w.Body.String())
	}
	<-entered
	if e := f.s.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	select {
	case <-joined:
	default:
		t.Fatal("Close returned before transfer join")
	}
}

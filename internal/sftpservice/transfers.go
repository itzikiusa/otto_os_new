package sftpservice

import (
	"context"
	"encoding/json"
	"os"
	"otto/internal/auth"
	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"otto/internal/expr"
	"otto/internal/httpjson"
	"otto/internal/identity"
	"otto/internal/orderedjson"
	"otto/internal/sftpruntime"
	"otto/internal/transcript"
	"strings"
	"sync/atomic"
	"time"
)

type Transfer struct {
	ID          string  `json:"id"`
	Direction   string  `json:"direction"`
	LocalPath   string  `json:"local_path"`
	RemotePath  string  `json:"remote_path"`
	Status      string  `json:"status"`
	Bytes       uint64  `json:"bytes"`
	TotalBytes  *uint64 `json:"total_bytes"`
	ElapsedSecs uint64  `json:"elapsed_secs"`
	Error       *string `json:"error"`
}
type transferJob struct {
	actor, connection string
	snapshot          Transfer
	touched           time.Time
	cancelled         atomic.Bool
	cancel            chan struct{}
}

func active(status string) bool { return status == "running" || status == "finalizing" }
func (s *Service) insertTransfer(actor, connection string, snapshot Transfer) (*transferJob, error) {
	s.jobsMu.Lock()
	defer s.jobsMu.Unlock()
	now := time.Now()
	for id, j := range s.jobs {
		if !active(j.snapshot.Status) && now.Sub(j.touched) >= 30*time.Minute {
			delete(s.jobs, id)
		}
	}
	if len(s.jobs) >= 128 {
		var oldest *transferJob
		for _, j := range s.jobs {
			if !active(j.snapshot.Status) && (oldest == nil || j.touched.Before(oldest.touched)) {
				oldest = j
			}
		}
		if oldest == nil {
			return nil, core.Error{Kind: core.Conflict, Detail: "too many active transfers"}
		}
		delete(s.jobs, oldest.snapshot.ID)
	}
	j := &transferJob{actor: actor, connection: connection, snapshot: snapshot, touched: now, cancel: make(chan struct{})}
	s.jobs[snapshot.ID] = j
	return j, nil
}
func (s *Service) updateTransfer(j *transferJob, snapshot Transfer) {
	s.jobsMu.Lock()
	j.snapshot = snapshot
	j.touched = time.Now()
	s.jobsMu.Unlock()
}
func (s *Service) listTransfers(ctx context.Context, a auth.Context, id string) ([]Transfer, error) {
	c, e := s.o.Repo.Get(ctx, id)
	if e != nil {
		return nil, e
	}
	if e = s.checkRole(ctx, a, c, auth.Editor); e != nil {
		return nil, e
	}
	s.jobsMu.Lock()
	visible := []Transfer{}
	for _, j := range s.jobs {
		if j.actor == a.EffectiveUser.ID && j.connection == id {
			visible = append(visible, j.snapshot)
		}
	}
	s.jobsMu.Unlock()
	for _, v := range visible {
		operation := "sftp_read"
		if v.Direction == "upload" {
			operation = "sftp_write"
		}
		if e = s.o.Policy.Authorize(ctx, a, c, operation); e != nil {
			return nil, e
		}
	}
	return visible, nil
}
func (s *Service) cancelTransfer(actor, connection, id string) error {
	s.jobsMu.Lock()
	defer s.jobsMu.Unlock()
	j, ok := s.jobs[id]
	if !ok || j.actor != actor || j.connection != connection {
		return core.Error{Kind: core.NotFound, Detail: "transfer"}
	}
	if j.snapshot.Status == "running" && j.cancelled.CompareAndSwap(false, true) {
		close(j.cancel)
	}
	return nil
}
func (s *Service) authorizeTransfer(ctx context.Context, original auth.Context, c connectionsrepo.Connection, operation string) error {
	user, e := identity.New(s.o.Repo.Pool()).Get(ctx, original.EffectiveUser.ID)
	if e != nil {
		return e
	}
	if user.Disabled {
		return forbidden("account disabled")
	}
	a := original
	a.EffectiveUser = user
	current, e := s.o.Repo.Get(ctx, c.ID)
	if e != nil {
		return e
	}
	if e = s.checkRole(ctx, a, current, auth.Editor); e != nil {
		return e
	}
	enforced, e := s.o.Policy.Enforced(ctx, c.ID)
	if e != nil {
		return e
	}
	if !user.IsRoot {
		return forbidden(HostPathRootOnly)
	}
	if !enforced {
		private, _ := s.o.Policy.OwnerPrivate(ctx)
		if private && !user.IsRoot && current.CreatedBy != user.ID {
			return forbidden("connection belongs to another user")
		}
	}
	if e = s.o.Policy.Authorize(ctx, a, current, operation); e != nil {
		return e
	}
	before, leftErr := orderedjson.Decode(c.Params)
	after, rightErr := orderedjson.Decode(current.Params)
	if leftErr != nil || rightErr != nil || !expr.ValueEqual(before, after) {
		return core.Error{Kind: core.Conflict, Detail: "connection settings changed during transfer"}
	}
	return nil
}
func (s *Service) startTransfer(ctx context.Context, a auth.Context, id string, body map[string]json.RawMessage, overwrite bool) (Transfer, error) {
	field := func(key string) string {
		value := httpjson.StringField(body, key)
		if value == nil {
			return ""
		}
		return *value
	}
	direction := field("direction")
	upload := direction == "upload"
	if !upload && direction != "download" {
		return Transfer{}, invalid("direction must be upload or download")
	}
	local, remote := field("local_path"), field("remote_path")
	if strings.TrimSpace(local) == "" || strings.TrimSpace(remote) == "" {
		return Transfer{}, invalid("local_path and remote_path are required")
	}
	timeout := uint64(600)
	if raw, ok := body["timeout_secs"]; ok && string(raw) != "null" {
		json.Unmarshal(raw, &timeout)
	}
	if timeout < 1 || timeout > 600 {
		return Transfer{}, invalid("timeout_secs must be between 1 and 600")
	}
	if e := s.hostRoot(ctx, a); e != nil {
		return Transfer{}, e
	}
	operation := "sftp_read"
	if upload {
		operation = "sftp_write"
	}
	c, lease, e := s.open(ctx, a, id, auth.Editor, operation)
	if e != nil {
		return Transfer{}, e
	}
	owned := false
	defer func() {
		if !owned {
			lease.Release()
		}
	}()
	local, e = ExpandHome(local, s.o.Home)
	if e != nil {
		return Transfer{}, e
	}
	if !upload {
		if info, err := os.Stat(local); err == nil && info.IsDir() {
			base := remoteBase(remote)
			if base == "" {
				return Transfer{}, invalid("remote_path must name a file")
			}
			local = transcript.JoinPath(local, base)
		}
	}
	var total *uint64
	if upload {
		info, err := os.Stat(local)
		if err != nil {
			return Transfer{}, invalid("local file: " + err.Error())
		}
		if !info.Mode().IsRegular() {
			return Transfer{}, invalid("upload source must be a file")
		}
		n := uint64(info.Size())
		total = &n
	} else if !overwrite {
		if _, err := os.Stat(local); err == nil {
			return Transfer{}, core.Error{Kind: core.Conflict, Detail: "download destination already exists; choose a new filename"}
		}
	}
	transferID := core.NewID()
	stageName := ".otto-transfer-" + transferID + ".part"
	stageLocal := stageName
	if parent := transcript.ParentPath(local); parent != nil {
		stageLocal = transcript.JoinPath(*parent, stageName)
	}
	remoteParent := "."
	if at := strings.LastIndexByte(remote, '/'); at >= 0 {
		remoteParent = remote[:at]
		if remoteParent == "" {
			remoteParent = "/"
		}
	}
	stageRemote := remoteParent + "/" + stageName
	snapshot := Transfer{ID: transferID, Direction: direction, LocalPath: local, RemotePath: remote, Status: "running", TotalBytes: total}
	// Admission shares the HTTP close fence, so Close cannot miss a new job.
	s.mu.Lock()
	if s.closed || s.life.Err() != nil {
		s.mu.Unlock()
		return Transfer{}, context.Canceled
	}
	job, e := s.insertTransfer(a.EffectiveUser.ID, id, snapshot)
	if e != nil {
		s.mu.Unlock()
		return Transfer{}, e
	}
	s.wg.Add(1)
	s.mu.Unlock()
	owned = true
	go func() {
		defer s.wg.Done()
		defer lease.Release()
		s.runTransfer(job, snapshot, a, c, lease.Session, stageLocal, stageRemote, time.Duration(timeout)*time.Second, operation, overwrite)
	}()
	return snapshot, nil
}
func (s *Service) runTransfer(job *transferJob, snapshot Transfer, a auth.Context, c connectionsrepo.Connection, session *sftpruntime.Session, stageLocal, stageRemote string, timeout time.Duration, operation string, overwrite bool) {
	started := time.Now()
	upload := snapshot.Direction == "upload"
	workCtx, stopWork := context.WithTimeout(s.life, timeout)
	defer stopWork()
	var result error
	if !upload {
		if parent := transcript.ParentPath(snapshot.LocalPath); parent != nil && *parent != "" {
			if e := os.MkdirAll(*parent, 0755); e != nil {
				result = invalid("local directory: " + e.Error())
			}
		}
	}
	if result == nil {
		transferCtx, cancelTransfer := context.WithCancel(workCtx)
		done := make(chan error, 1)
		go func() {
			if upload {
				done <- session.Upload(transferCtx, snapshot.LocalPath, stageRemote)
			} else {
				done <- session.Download(transferCtx, snapshot.RemotePath, stageLocal)
			}
		}()
		probe := newProbeSchedule(time.Now())
		nextTickAt := time.Now()
		nextTick := time.NewTimer(0)
		finished := false
		for !finished {
			if job.cancelled.Load() {
				result = core.Error{Kind: core.Conflict, Detail: "transfer cancelled"}
				cancelTransfer()
				<-done
				break
			}
			// A completed transfer wins over an authorization/progress tick.
			select {
			case result = <-done:
				finished = true
				continue
			default:
			}
			select {
			case <-job.cancel:
				result = core.Error{Kind: core.Conflict, Detail: "transfer cancelled"}
				cancelTransfer()
				<-done
				finished = true
			case <-workCtx.Done():
				if s.life.Err() != nil {
					result = s.life.Err()
				} else {
					result = core.Error{Kind: core.Upstream, Detail: "transfer timed out"}
				}
				cancelTransfer()
				<-done
				finished = true
			case result = <-done:
				finished = true
			case <-nextTick.C:
				result = s.authorizeTransfer(workCtx, a, c, operation)
				if result != nil {
					cancelTransfer()
					<-done
					finished = true
					continue
				}
				snapshot.ElapsedSecs = uint64(time.Since(started) / time.Second)
				if upload {
					if probe.ready(time.Now()) {
						n, e := session.FileSize(workCtx, stageRemote)
						probe.record(time.Now(), e == nil)
						if e == nil {
							snapshot.Bytes = n
						}
					}
				} else if info, e := os.Stat(stageLocal); e == nil {
					snapshot.Bytes = uint64(info.Size())
				}
				s.updateTransfer(job, snapshot)
				nextTickAt = nextTickAt.Add(time.Second)
				nextTick.Reset(time.Until(nextTickAt))
			}
		}
		nextTick.Stop()
		cancelTransfer()
	}
	unknown := false
	if result == nil {
		result = s.authorizeTransfer(s.life, a, c, operation)
		if result == nil && job.cancelled.Load() {
			result = core.Error{Kind: core.Conflict, Detail: "transfer cancelled"}
		}
		if result == nil {
			snapshot.Status = "finalizing"
			s.updateTransfer(job, snapshot)
			if upload {
				renameErr := session.Rename(s.life, stageRemote, snapshot.RemotePath)
				if renameErr != nil && overwrite {
					if rmErr := session.Remove(s.life, snapshot.RemotePath); rmErr == nil {
						renameErr = session.Rename(s.life, stageRemote, snapshot.RemotePath)
					}
				}
				if renameErr != nil {
					unknown = true
					result = core.Error{Kind: core.Upstream, Detail: "could not confirm remote publication; inspect the destination before retrying: " + renameErr.Error()}
				} else if snapshot.TotalBytes != nil {
					snapshot.Bytes = *snapshot.TotalBytes
				}
			} else {
				if info, e := os.Stat(stageLocal); e == nil {
					snapshot.Bytes = uint64(info.Size())
				}
				total := snapshot.Bytes
				snapshot.TotalBytes = &total
				var finalizeErr error
				if overwrite {
					finalizeErr = os.Rename(stageLocal, snapshot.LocalPath)
				} else {
					finalizeErr = os.Link(stageLocal, snapshot.LocalPath)
				}
				if finalizeErr != nil {
					result = core.Error{Kind: core.Conflict, Detail: "cannot finalize download: " + finalizeErr.Error()}
				}
			}
		}
	}
	snapshot.ElapsedSecs = uint64(time.Since(started) / time.Second)
	switch {
	case result == nil:
		snapshot.Status = "completed"
	case unknown:
		snapshot.Status = "outcome_unknown"
	case job.cancelled.Load():
		snapshot.Status = "cancelled"
	case time.Since(started) >= timeout:
		snapshot.Status = "timed_out"
	default:
		snapshot.Status = "failed"
	}
	if result != nil {
		message := result.Error()
		snapshot.Error = &message
	}
	s.updateTransfer(job, snapshot)
	if upload && snapshot.Status != "completed" {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		session.Remove(cleanup, stageRemote)
		cancel()
	}
	if !upload {
		os.Remove(stageLocal)
	}
}

type probeSchedule struct {
	next     time.Time
	failures uint32
}

func newProbeSchedule(now time.Time) *probeSchedule { return &probeSchedule{next: now} }
func (p *probeSchedule) ready(now time.Time) bool   { return !now.Before(p.next) }
func (p *probeSchedule) record(now time.Time, success bool) {
	if success {
		p.failures = 0
	} else if p.failures < 3 {
		p.failures++
	}
	p.next = now.Add(time.Second * time.Duration(1<<p.failures))
}

package clickhousetransfer

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"otto/internal/auth"
	"otto/internal/aws"
	"otto/internal/core"
	"otto/internal/dbdrivers/clickhouse"
)

func liveToken(t *testing.T, s *Service, user string) (*auth.Repo, string, LiveAuthorization) {
	t.Helper()
	repo := auth.New(s.store)
	token, e := repo.Issue(context.Background(), user)
	if e != nil {
		t.Fatal(e)
	}
	return repo, token, func(ctx context.Context) error {
		actor, e := repo.Authenticate(ctx, token)
		if e != nil {
			return e
		}
		if actor.EffectiveUser.ID != user {
			return core.Error{Kind: core.Forbidden, Detail: "credential actor changed"}
		}
		return nil
	}
}
func TestAsyncJobsRequireActualLiveCredentialsAndKeepSecretsOutOfSnapshot(t *testing.T) {
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("failed query unexpectedly published to object peer")
	}))
	defer peer.Close()
	source := framedPeer(t, []byte{1}, true)
	defer source.Close()
	s, _, conn, user, other := actualTransferService(t, source.URL)
	defer s.Close()
	ctx := auth.WithRequestCredential(context.Background(), auth.RequestCredential{})
	req := clickhouse.RawExportRequest{Database: "default", Statement: "SELECT 1", Options: clickhouse.RawOptions{Format: "RowBinary"}}
	dest := aws.S3SignedURL{Method: "PUT", URL: peer.URL + "?X-Amz-Signature=never-in-a-job&X-Amz-Security-Token=private-job-token", Headers: map[string]string{"x-private": "private-header"}}
	if _, e := s.StartExportURL(ctx, conn, user, req, dest, nil); e == nil {
		t.Fatal("nil live authorization admitted a job")
	}
	repo, token, authorize := liveToken(t, s, user)
	if e := repo.Revoke(ctx, token); e != nil {
		t.Fatal(e)
	}
	if _, e := s.StartExportURL(ctx, conn, user, req, dest, authorize); e == nil {
		t.Fatal("revoked original credential admitted a job")
	}
	_, _, authorize = liveToken(t, s, user)
	job, e := s.StartExportURL(ctx, conn, user, req, dest, authorize)
	if e != nil {
		t.Fatal(e)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		job, e = s.GetJob(ctx, user, job.ID)
		if e != nil {
			t.Fatal(e)
		}
		if job.State == JobFailed {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("real failing transfer job did not terminate: %+v", job)
		}
		time.Sleep(time.Millisecond)
	}
	raw, e := json.Marshal(job)
	if e != nil {
		t.Fatal(e)
	}
	for _, secret := range []string{"never-in-a-job", "private-job-token", "private-header", "X-Amz"} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("credential material reached serialized job")
		}
	}
	_, e = s.GetJob(ctx, other, job.ID)
	var denied core.Error
	if !errors.As(e, &denied) || denied.Kind != core.NotFound {
		t.Fatalf("nonowner saw job: %v", e)
	}
}
func TestOriginalCredentialRevocationInterruptsIdleSharedGuard(t *testing.T) {
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer peer.Close()
	s, _, _, user, _ := actualTransferService(t, peer.URL)
	defer s.Close()
	repo, token, authorize := liveToken(t, s, user)
	reader, writer := io.Pipe()
	defer writer.Close()
	guard, e := guardBody(context.Background(), reader, authorize)
	if e != nil {
		t.Fatal(e)
	}
	defer guard.Close()
	done := make(chan error, 1)
	go func() { var one [1]byte; _, e := guard.Read(one[:]); done <- e }()
	if e = repo.Revoke(context.Background(), token); e != nil {
		t.Fatal(e)
	}
	select {
	case e := <-done:
		var problem core.Error
		if !errors.As(e, &problem) || problem.Kind != core.Unauthorized {
			t.Fatalf("original credential revoke lost: %v", e)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("idle original credential was not checked")
	}
}

func TestQueuedJobUsesDetachedRequestAndStopsOnActualTokenExpiry(t *testing.T) {
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("queued expired job performed network IO") }))
	defer peer.Close()
	s, _, conn, user, _ := actualTransferService(t, peer.URL)
	defer s.Close() // Occupy the real bounded admission slot, without creating a successful fake engine.
	s.jobSlots = make(chan struct{}, 1)
	s.jobSlots <- struct{}{}
	_, _, authorize := liveToken(t, s, user)
	ctx, cancel := context.WithCancel(auth.WithRequestCredential(context.Background(), auth.RequestCredential{}))
	job, e := s.StartExportURL(ctx, conn, user, clickhouse.RawExportRequest{Database: "default", Statement: "SELECT 1", Options: clickhouse.RawOptions{Format: "RowBinary"}}, aws.S3SignedURL{Method: "PUT", URL: peer.URL}, authorize)
	if e != nil {
		t.Fatal(e)
	}
	cancel()
	if j, e := s.GetJob(context.Background(), user, job.ID); e != nil || j.State != JobPending {
		t.Fatalf("request cancellation killed owned queued job %+v %v", j, e)
	}
	if _, e = s.store.Writer.Exec("UPDATE auth_sessions SET expires_at='2000-01-01T00:00:00Z' WHERE user_id=?", user); e != nil {
		t.Fatal(e)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		j, e := s.GetJob(context.Background(), user, job.ID)
		if e != nil {
			t.Fatal(e)
		}
		if j.State == JobFailed {
			if j.StartedAt != nil || j.MayHavePartialEffects || j.Error == nil || *j.Error != "unauthorized" {
				t.Fatalf("bad expired job snapshot %+v", j)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("expired queued credential job retained %+v", j)
		}
		time.Sleep(time.Millisecond)
	}
}
func TestCloseJoinsAcceptedQueuedJobsAndRejectsFurtherAdmission(t *testing.T) {
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("closed queued job performed network IO") }))
	defer peer.Close()
	s, _, conn, user, _ := actualTransferService(t, peer.URL)
	s.jobSlots = make(chan struct{}, 1)
	s.jobSlots <- struct{}{}
	_, _, authorize := liveToken(t, s, user)
	req := clickhouse.RawExportRequest{Database: "default", Statement: "SELECT 1", Options: clickhouse.RawOptions{Format: "RowBinary"}}
	dest := aws.S3SignedURL{Method: "PUT", URL: peer.URL}
	job, e := s.StartExportURL(context.Background(), conn, user, req, dest, authorize)
	if e != nil {
		t.Fatal(e)
	}
	done := make(chan error, 1)
	go func() { done <- s.Close() }()
	select {
	case e := <-done:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(time.Second):
		t.Fatal("Close did not join accepted jobs")
	}
	j, e := s.GetJob(context.Background(), user, job.ID)
	if e != nil || j.State != JobCanceled || j.FinishedAt == nil {
		t.Fatalf("closed job not joined %+v %v", j, e)
	}
	if _, e = s.StartExportURL(context.Background(), conn, user, req, dest, authorize); e == nil {
		t.Fatal("closed service admitted work")
	}
}

func TestAccountJobRechecksActualAccountBeforeSnapshot(t *testing.T) {
	source := framedPeer(t, []byte{0xff, 0, 1, 2}, false)
	defer source.Close()
	s, _, conn, user, _ := actualTransferService(t, source.URL)
	defer s.Close()
	dest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.Copy(io.Discard, r.Body) }))
	defer dest.Close()
	account := attachAWS(t, s, user, dest.URL, nil, nil)
	_, _, authorize := liveToken(t, s, user)
	job, e := s.StartExportS3(context.Background(), conn, user, clickhouse.RawExportRequest{Database: "default", Statement: "SELECT toUInt32(33620223)", Options: clickhouse.RawOptions{Format: "RowBinary"}}, S3Destination{S3Object: S3Object{AccountID: account, Bucket: "fixture-bucket", Key: "raw.bin", PathStyle: true, ExpiresIn: 60}, Mode: S3PresignedPUT, Overwrite: true}, authorize)
	if e != nil {
		t.Fatal(e)
	}
	s.mu.Lock()
	entry := s.jobs[job.ID]
	s.mu.Unlock()
	select {
	case <-entry.done:
	case <-time.After(5 * time.Second):
		t.Fatal("actual S3 job did not finish")
	}
	if got := entry.snapshot(); got.State != JobSucceeded {
		t.Fatalf("actual S3 job %+v", got)
	}
	if _, e = s.store.Writer.Exec("DELETE FROM aws_accounts WHERE id=?", account); e != nil {
		t.Fatal(e)
	}
	_, e = s.GetJob(context.Background(), user, job.ID)
	var denied core.Error
	if !errors.As(e, &denied) || denied.Kind != core.NotFound {
		t.Fatalf("removed account still visible through job snapshot: %v", e)
	}
}

func TestExplicitSourceJobRetainsLiveAccountBinding(t *testing.T) {
	peer := framedPeer(t, nil, false)
	defer peer.Close()
	s, _, conn, user, _ := actualTransferService(t, peer.URL)
	defer s.Close()
	account := attachAWS(t, s, user, "http://127.0.0.1:1", nil, nil)
	_, _, authorize := liveToken(t, s, user)
	// Hold both actual job admission slots so the test can revoke an account
	// while the accepted job is queued, without replacing its real DB or AWS.
	for i := 0; i < cap(s.jobSlots); i++ {
		s.jobSlots <- struct{}{}
	}
	job, e := s.StartImportS3Source(context.Background(), conn, user, clickhouse.RawImportRequest{Database: "default", Table: "fixture", Options: clickhouse.RawOptions{Format: "RowBinary"}}, S3Source{S3Object: S3Object{AccountID: account, Bucket: "fixture-bucket", Key: "raw.bin"}, Mode: S3CLIDownload, MaxBytes: 4}, true, authorize)
	if e != nil {
		t.Fatal(e)
	}
	s.mu.Lock()
	entry := s.jobs[job.ID]
	s.mu.Unlock()
	if _, e = s.store.Writer.Exec("DELETE FROM aws_accounts WHERE id=?", account); e != nil {
		t.Fatal(e)
	}
	select {
	case <-entry.done:
	case <-time.After(3 * time.Second):
		t.Fatal("queued job ignored removed account")
	}
	got := entry.snapshot()
	if got.State != JobFailed || got.StartedAt != nil || got.MayHavePartialEffects {
		t.Fatalf("queued account revocation %+v", got)
	}
}

func TestAuthorizedSynchronousOperationRequiresOriginalLiveCredential(t *testing.T) {
	peer := framedPeer(t, nil, false)
	defer peer.Close()
	s, _, _, user, _ := actualTransferService(t, peer.URL)
	defer s.Close()
	called := false
	if e := s.RunAuthorized(context.Background(), nil, func(context.Context) error { called = true; return nil }); e == nil || called {
		t.Fatal("missing original credential admitted synchronous operation")
	}
	repo, token, authorize := liveToken(t, s, user)
	started := make(chan struct{})
	finished := make(chan error, 1)
	go func() {
		finished <- s.RunAuthorized(context.Background(), authorize, func(ctx context.Context) error { close(started); <-ctx.Done(); return ctx.Err() })
	}()
	<-started
	if e := repo.Revoke(context.Background(), token); e != nil {
		t.Fatal(e)
	}
	select {
	case e := <-finished:
		var typed core.Error
		if !errors.As(e, &typed) || typed.Kind != core.Unauthorized {
			t.Fatalf("original revoke not propagated %v", e)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("synchronous operation ignored original credential revoke")
	}
}

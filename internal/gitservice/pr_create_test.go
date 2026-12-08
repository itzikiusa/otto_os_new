package gitservice

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/secrets"
	"reflect"
	"sync"
	"testing"
)

// Sequencing probe only: this does not claim a production proof host is wired.
type createSequenceProof struct {
	mu        sync.Mutex
	steps     *[]string
	workspace string
	deny      bool
}

func (p *createSequenceProof) append(s string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	*p.steps = append(*p.steps, s)
}
func (p *createSequenceProof) CheckPRAllowed(_ context.Context, w string, r CreatePrRequest) error {
	p.append("proof")
	if p.deny || w != p.workspace || r.Title != "Private fixture" {
		return core.Error{Kind: core.Forbidden, Detail: "private proof denied"}
	}
	return nil
}
func (p *createSequenceProof) AfterPRCreated(_ context.Context, r Repo, n uint64, _ CreatePrRequest, _ CIStatus) error {
	p.append("after")
	if r.WorkspaceID != p.workspace || n != 7 {
		return errors.New("wrong proof association")
	}
	return errors.New("private best-effort after failure")
}

func TestCreatePRForRepoProofFailsBeforeProviderResolution(t *testing.T) {
	steps := []string{}
	proof := &createSequenceProof{steps: &steps, workspace: "w", deny: true}
	_, e := CreatePRForRepo(context.Background(), auth.Context{}, Repo{WorkspaceID: "w"}, CreatePrRequest{Title: "Private fixture"}, ProviderContextOptions{}, proof)
	var problem core.Error
	if !errors.As(e, &problem) || problem.Kind != core.Forbidden || !reflect.DeepEqual(steps, []string{"proof"}) {
		t.Fatal(e, steps)
	}
	linked := "private-proof-id"
	_, e = CreatePRForRepo(context.Background(), auth.Context{}, Repo{}, CreatePrRequest{ProofPackID: &linked}, ProviderContextOptions{}, nil)
	if !errors.As(e, &problem) || problem.Kind != core.Upstream || problem.Detail != "proof service is unavailable for a linked PR request" {
		t.Fatal(e)
	}
}

func TestCreatePRForRepoActualPrivateForgeAndBestEffortAfterHook(t *testing.T) {
	store, user, ws := storeFixture(t)
	ctx := context.Background()
	steps := []string{}
	proof := &createSequenceProof{steps: &steps, workspace: ws}
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer private-token" {
			t.Error("missing actual private credential")
		}
		switch r.Method + " " + r.URL.Path {
		case "POST /repos/team/repo/pulls":
			proof.append("create")
			io.WriteString(w, `{"number":7,"title":"Private fixture","state":"open","html_url":"https://example.invalid/private/7"}`)
		case "GET /repos/team/repo/pulls/7":
			proof.append("ci")
			io.WriteString(w, `{"number":7,"head":{"sha":""}}`)
		default:
			t.Error("unexpected private request", r.Method, r.URL)
			w.WriteHeader(404)
		}
	}))
	defer peer.Close()
	credentials := secrets.NewFileStore(t.TempDir())
	if e := credentials.Put("private-ref", "private-token"); e != nil {
		t.Fatal(e)
	}
	account, e := store.CreateAccount(ctx, NewAccount{UserID: user, Provider: "github", TokenRef: "private-ref"})
	if e != nil {
		t.Fatal(e)
	}
	repo, e := store.CreateRepo(ctx, NewRepo{WorkspaceID: ws, Name: "private", Path: t.TempDir(), RemoteURL: ptr("https://github.com/team/repo.git"), Provider: ptr("github"), GitAccountID: &account.ID})
	if e != nil {
		t.Fatal(e)
	}
	opts := ProviderContextOptions{Store: store, Secrets: credentials,
		RefreshRemote: func(ctx context.Context, r Repo) (Repo, error) {
			proof.append("refresh")
			return RefreshRepoRemote(ctx, store, r, r.RemoteURL)
		},
		CanEditWorkspace: func(ctx context.Context, a auth.Context, w string) error {
			return access.NewRoleChecker(store.state).Check(ctx, a.EffectiveUser, w, auth.Editor)
		},
		ProviderFactory: func(_ Account, token string) (GitProvider, error) {
			return newGithubWithBase(token, peer.URL, ProviderHTTPOptions{Cache: NewProviderPageCache()}), nil
		},
	}
	result, e := CreatePRForRepo(ctx, auth.Context{EffectiveUser: identity.User{ID: user}}, repo, CreatePrRequest{Title: "Private fixture", SourceBranch: "feature", TargetBranch: "main"}, opts, proof)
	if e != nil || result.Number != 7 {
		t.Fatal(result, e)
	}
	proof.mu.Lock()
	got := append([]string(nil), steps...)
	proof.mu.Unlock()
	if !reflect.DeepEqual(got, []string{"proof", "refresh", "create", "ci", "after"}) {
		t.Fatal(got)
	}
	_, e = CreatePRForRepo(ctx, auth.Context{EffectiveUser: identity.User{ID: "foreign"}}, repo, CreatePrRequest{Title: "Private fixture"}, opts, nil)
	var problem core.Error
	if !errors.As(e, &problem) || problem.Kind != core.Forbidden {
		t.Fatal("foreign credential used", e)
	}
}

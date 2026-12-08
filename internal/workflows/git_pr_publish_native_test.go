//go:build (darwin || linux) && cgo && !otto_git_plugin_only

package workflows

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"otto/internal/gitservice"
	"otto/internal/identity"
	"otto/internal/secrets"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

type gitFixtureCredentialReader struct {
	actual *secrets.FileStore
	reads  atomic.Int64
}

func (s *gitFixtureCredentialReader) Get(key string) (string, bool, error) {
	s.reads.Add(1)
	return s.actual.Get(key)
}

type workflowForgeTransport struct {
	peer *url.URL
	next http.RoundTripper
}

func (r workflowForgeTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	if request.URL.Scheme != "https" || request.URL.Host != "api.github.com" {
		return nil, fmt.Errorf("private forge rejected unexpected destination %s", request.URL.Host)
	}
	copy := request.Clone(request.Context())
	u := *request.URL
	copy.URL = &u
	copy.URL.Scheme = r.peer.Scheme
	copy.URL.Host = r.peer.Host
	copy.Host = r.peer.Host
	return r.next.RoundTrip(copy)
}

func TestWorkflowGitPRPrivatePublicationAndOwnerBeforePush(t *testing.T) {
	for _, foreign := range []bool{false, true} {
		t.Run(map[bool]string{false: "actual-private-forge", true: "foreign-account-denied-before-push"}[foreign], func(t *testing.T) {
			s, store, repo, root := gitWorkflowFixture(t)
			ctx := context.Background()
			bare := t.TempDir()
			workflowFixtureGit(t, bare, "init", "--bare")
			remote := "https://github.com/team/private.git"
			workflowFixtureGit(t, root, "remote", "add", "origin", remote)
			workflowFixtureGit(t, root, "config", "url."+bare+".insteadOf", remote)
			wt := filepath.Join(t.TempDir(), "owned")
			workflowFixtureGit(t, root, "worktree", "add", "-b", "ABC-7-private", wt, "main")
			if e := os.WriteFile(filepath.Join(wt, "changed"), []byte("private new work\n"), 0600); e != nil {
				t.Fatal(e)
			}
			credentials := &gitFixtureCredentialReader{actual: secrets.NewFileStore(t.TempDir())}
			if e := credentials.actual.Put("private-git-token", "fixture-secret"); e != nil {
				t.Fatal(e)
			}
			owner := "u"
			if foreign {
				u, e := identity.New(store.db).Create(ctx, "foreign-git-owner", "none", "Foreign", false)
				if e != nil {
					t.Fatal(e)
				}
				owner = u.ID
			}
			account, e := s.o.Git.Store.CreateAccount(ctx, gitservice.NewAccount{UserID: owner, Provider: "github", TokenRef: "private-git-token"})
			if e != nil {
				t.Fatal(e)
			}
			repo, e = gitservice.RefreshRepoRemote(ctx, s.o.Git.Store, repo, &remote)
			if e != nil {
				t.Fatal(e)
			}
			repo, e = s.o.Git.Store.SetRepoAccount(ctx, repo.ID, &account.ID)
			if e != nil {
				t.Fatal(e)
			}
			var creates atomic.Int64
			peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer fixture-secret" {
					t.Error("wrong actual credential")
				}
				switch r.Method + " " + r.URL.Path {
				case "POST /repos/team/private/pulls":
					creates.Add(1)
					// Source providers/github.rs::create_pr_body uses GitHub's four
					// fields, not the internal Otto CreatePrRequest wire names.
					// allow_unproven belongs to the host proof gate, never GitHub.
					var req map[string]json.RawMessage
					if e := json.NewDecoder(r.Body).Decode(&req); e != nil {
						t.Error(e)
					}
					expected := map[string]string{"title": "ABC-7 Private pull request", "body": "Actual private PTY draft", "head": "ABC-7-private", "base": "main"}
					if len(req) != len(expected) {
						t.Error("unexpected GitHub create fields", req)
					}
					for key, want := range expected {
						var got string
						if e := json.Unmarshal(req[key], &got); e != nil || got != want {
							t.Error(key, string(req[key]), want, e)
						}
					}

					io.WriteString(w, `{"number":7,"title":"ABC-7 Private pull request","state":"open","html_url":"https://example.invalid/private/7"}`)
				case "GET /repos/team/private/pulls/7":
					io.WriteString(w, `{"number":7,"head":{"sha":""}}`)
				default:
					t.Error("unexpected private forge request", r.Method, r.URL)
					w.WriteHeader(404)
				}
			}))
			defer peer.Close()
			peerURL, e := url.Parse(peer.URL)
			if e != nil {
				t.Fatal(e)
			}
			s.o.Git.ProviderContext.Secrets = credentials
			s.o.Git.ProviderContext.ProviderFactory = func(_ gitservice.Account, token string) (gitservice.GitProvider, error) {
				return gitservice.NewGithub(token, gitservice.ProviderHTTPOptions{Client: &http.Client{Transport: workflowForgeTransport{peerURL, http.DefaultTransport}}, Cache: gitservice.NewProviderPageCache()}), nil
			}
			wf, e := store.Create(ctx, "w", "Private publish", "", "", Graph{Nodes: []Node{{ID: "pr", Kind: "git_pr", Params: encodeRaw(map[string]any{"repo_id": repo.ID, "base": "main", "provider": "claude", "open": true})}}}, "u")
			if e != nil {
				t.Fatal(e)
			}
			r, e := s.Start(ctx, StartRequest{WorkflowID: wf.ID, WorkspaceID: "w", CreatedBy: strPtr("u"), Input: encodeRaw(map[string]any{"repo_id": repo.ID, "worktree": wt})})
			if e != nil {
				t.Fatal(e)
			}
			got := awaitWorkflow(t, store, r.ID)
			awaitOwnedExit(t, s, r.ID)
			refs := workflowFixtureGit(t, bare, "for-each-ref", "--format=%(refname)", "refs/heads/")
			if foreign {
				if got.Status != RunError || got.Nodes[0].Error == nil || !strings.Contains(*got.Nodes[0].Error, "not the account owner") || !strings.Contains(*got.Nodes[0].Error, "asked to open a PR but none opened") {
					t.Fatal(got)
				}
				if credentials.reads.Load() != 0 || creates.Load() != 0 || refs != "" {
					t.Fatal("denied account performed side effects", credentials.reads.Load(), creates.Load(), refs)
				}
			} else {
				var out struct {
					Opened      bool
					Number      uint64
					URL         string
					OpenedCount uint64 `json:"opened_count"`
					Description *string
				}
				if e := json.Unmarshal(got.Nodes[0].Output, &out); e != nil || got.Status != RunSuccess || !out.Opened || out.Number != 7 || out.URL != "https://example.invalid/private/7" || out.OpenedCount != 1 || out.Description != nil || !strings.Contains(refs, "refs/heads/ABC-7-private") {
					t.Fatal(got, string(got.Nodes[0].Output), refs, e)
				}
				if creates.Load() != 1 || credentials.reads.Load() != 2 {
					t.Fatal(creates.Load(), credentials.reads.Load())
				}
			}
			if s.o.Agents.Manager.LiveCount() != 0 {
				t.Fatal("PR drafting session survived operation")
			}
		})
	}
}

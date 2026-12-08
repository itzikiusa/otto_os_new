package product

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"unicode/utf8"

	"otto/internal/access"
	"otto/internal/identity"
	"otto/internal/productrepo"
)

func TestDiscoverySourceLossyPathTextPreservesRawFilesystemReads(t *testing.T) {
	for _, kind := range []string{"stored-generated-cwd", "attachment-display-and-raw-read"} {
		t.Run(kind, func(t *testing.T) {
			o, r := runtimeFixture(t)
			ctx := context.Background()
			if _, e := o.Store.Writer.Exec(`INSERT INTO workspaces(id,name,root_path,created_at)VALUES('ws','Private path text',?,'2026-01-01T00:00:00Z'); INSERT INTO workspace_members(workspace_id,user_id,role)VALUES('ws','owner','editor')`, t.TempDir()); e != nil {
				t.Fatal(e)
			}
			user, e := identity.New(o.Store).Get(ctx, "owner")
			if e != nil {
				t.Fatal(e)
			}
			rawRoot := filepath.Join(t.TempDir(), "raw-"+string([]byte{0xf0, 0x9f}))
			d := &DiscoveryChat{options: DiscoveryChatOptions{Runtime: r, DataDir: rawRoot}, roles: access.NewRoleChecker(o.Store)}
			story, e := o.Repository.CreateStory(ctx, productrepo.NewStory{WorkspaceID: "ws", SourceKind: "draft", Title: "Path text", Stage: "draft", TreeKind: "story", CreatedBy: user.ID})
			if e != nil {
				t.Fatal(e)
			}
			wantRoot := strings.TrimSuffix(rawRoot, string([]byte{0xf0, 0x9f})) + "�"
			if kind == "stored-generated-cwd" {
				chat, e := d.CreateChat(ctx, user, story.ID, CreateDiscoveryChatRequest{})
				if e != nil {
					t.Fatal(e)
				}
				if !utf8.ValidString(chat.CWD) || !strings.HasPrefix(chat.CWD, wantRoot+"/product/discovery-chat/") {
					t.Fatalf("source to_string_lossy must replace one incomplete prefix: raw=%x cwd=%q", []byte(rawRoot), chat.CWD)
				}
				linked := "/owned/alias/../linked"
				if _, e = o.Repository.UpdateStory(ctx, story.ID, productrepo.StoryPatch{CWD: ptr(&linked)}); e != nil {
					t.Fatal(e)
				}
				chat, e = d.CreateChat(ctx, user, story.ID, CreateDiscoveryChatRequest{})
				if e != nil || chat.CWD != linked {
					t.Fatal("user-linked source spelling changed", chat, e)
				}
			} else {
				// APFS refuses ill-formed UTF8 filename components. Preserve a real
				// filesystem proof in either case: raw content on permissive FS,
				// or an unread valid replacement-path decoy on APFS (no skip).
				rawAvailable := true
				if e = os.MkdirAll(rawRoot, 0700); e != nil {
					if !errors.Is(e, syscall.EILSEQ) {
						t.Fatal(e)
					}
					rawAvailable = false
				}
				if rawAvailable {
					if e = os.WriteFile(filepath.Join(rawRoot, "mockup.md"), []byte("unique raw filesystem inline"), 0600); e != nil {
						t.Fatal(e)
					}
				}
				if e = os.MkdirAll(wantRoot, 0700); e != nil {
					t.Fatal(e)
				}
				if e = os.WriteFile(filepath.Join(wantRoot, "mockup.md"), []byte("lossy replacement decoy must not be read"), 0600); e != nil {
					t.Fatal(e)
				}
				if _, e = o.Repository.CreateAttachment(ctx, productrepo.NewAttachment{StoryID: story.ID, WorkspaceID: "ws", Filename: "mockup.md", Mime: "text/markdown", StoragePath: "mockup.md", Kind: "mockup", Source: "upload", CreatedBy: user.ID}); e != nil {
					t.Fatal(e)
				}
				text := d.assembleContext(ctx, story.ID)
				if !utf8.ValidString(text) || !strings.Contains(text, " at "+wantRoot+"/mockup.md\n") {
					t.Fatalf("source lossy display boundary: context=%q", text)
				}
				if strings.Contains(text, "lossy replacement decoy") || strings.Contains(text, "unique raw filesystem inline") != rawAvailable {
					t.Fatalf("raw filesystem read must remain distinct from display: available=%v context=%q", rawAvailable, text)
				}

			}
		})
	}
}

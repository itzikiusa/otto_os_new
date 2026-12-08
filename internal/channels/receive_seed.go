package channels

import (
	"context"
	"errors"
	"fmt"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"os"
	"otto/internal/channelmodel"
	"otto/internal/channelsrepo"
	"otto/internal/core"
	"otto/internal/secrets"
	"otto/internal/state"
	"otto/internal/workspaces"
	"strings"
	"syscall"
	"unicode/utf8"
)

const seedSlackInstructions = "When you finish, reply in this Slack thread with a concise summary and attach a markdown file (investigation.md) with full details."
const seedTelegramInstructions = "When you finish, reply with a concise summary of the results."

// SeedOptions captures the host environment. Files outside the workspace are
// legitimate source inputs; tests supply explicit private paths and never read
// the user's real .loom.env. Nil Home/LoomEnv means the variable was absent.
type SeedOptions struct {
	Store         *state.Store
	Secrets       secrets.SecretStore
	WorkspaceID   string
	Home, LoomEnv *string
}

func seedParseEnv(content string) map[string]string {
	out := make(map[string]string)
	for _, line := range strings.Split(content, "\n") {
		s := strings.TrimSpace(line)
		if s == "" || strings.HasPrefix(s, "#") {
			continue
		}
		if key, value, ok := strings.Cut(s, "="); ok {
			key = strings.TrimSpace(key)
			if key != "" {
				out[key] = strings.TrimSpace(value)
			}
		}
	}
	return out
}
func seedLoomPath(o SeedOptions) string {
	if o.LoomEnv != nil {
		if _, e := os.Stat(*o.LoomEnv); e == nil {
			return *o.LoomEnv
		}
	}
	if o.Home != nil {
		path := *o.Home
		if path != "" && !strings.HasSuffix(path, "/") {
			path += "/"
		}
		path += "claude_ade/.loom.env"
		if _, e := os.Stat(path); e == nil {
			return path
		}
	}
	return ""
}
func SeedFromLoom(ctx context.Context, o SeedOptions) ([]channelmodel.Integration, error) {
	out := []channelmodel.Integration{}
	path := seedLoomPath(o)
	if path == "" {
		return out, nil
	}
	raw, e := os.ReadFile(path)
	if e != nil {
		return nil, core.Error{Kind: core.Internal, Detail: fmt.Sprintf("read %s: %s", path, seedIOError(e))}
	}
	if !utf8.Valid(raw) {
		return nil, core.Error{Kind: core.Internal, Detail: "read " + path + ": stream did not contain valid UTF-8"}
	}
	ws, e := workspaces.New(o.Store).Get(ctx, o.WorkspaceID)
	if e != nil {
		return nil, e
	}
	values := seedParseEnv(string(raw))
	name := cases.Upper(language.Und).String(ws.Name)
	get := func(suffix string) string {
		v := values["LOOM_"+name+"_"+suffix]
		if v != "" {
			return v
		}
		return values["LOOM_DEFAULT_"+suffix]
	}
	repo := channelsrepo.NewIntegrationsRepo(o.Store)
	for _, c := range []channelmodel.Channel{channelmodel.Slack, channelmodel.Telegram} {
		prefix := "SLACK"
		instructions := seedSlackInstructions
		if c == channelmodel.Telegram {
			prefix = "TELEGRAM"
			instructions = seedTelegramInstructions
		}
		token := get(prefix + "_TOKEN")
		if token == "" {
			continue
		}
		botRef := "chan-bot-" + o.WorkspaceID + "-" + string(c)
		if e = o.Secrets.Put(botRef, token); e != nil {
			return nil, e
		}
		var appRef *string
		if c == channelmodel.Slack {
			if tok := get("SLACK_APP_TOKEN"); tok != "" {
				ref := "chan-app-" + o.WorkspaceID + "-slack"
				if e = o.Secrets.Put(ref, tok); e != nil {
					return nil, e
				}
				appRef = &ref
			}
		}
		if e = repo.Upsert(ctx, channelsrepo.IntegrationInput{WorkspaceID: o.WorkspaceID, Channel: c, Enabled: false, BotTokenRef: &botRef, AppTokenRef: appRef, AllowedUsers: get(prefix + "_ALLOWED_USERS"), AgentReply: true, ReplyInstructions: instructions}); e != nil {
			return nil, e
		}
		v, e := repo.Get(ctx, o.WorkspaceID, c)
		if e != nil {
			return nil, e
		}
		if v != nil {
			out = append(out, *v)
		}
	}
	return out, nil
}

// Source std::io::Error display excludes the Go PathError operation wrapper.
func seedIOError(err error) string {
	var no syscall.Errno
	if errors.As(err, &no) {
		text := no.Error()
		if len(text) > 0 && text[0] >= 'a' && text[0] <= 'z' {
			text = string(text[0]-32) + text[1:]
		}
		return fmt.Sprintf("%s (os error %d)", text, no)
	}
	return err.Error()
}

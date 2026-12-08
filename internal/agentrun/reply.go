package agentrun

import (
	"encoding/json"
	"fmt"
	"os"
	"otto/internal/serdejson"
	"path/filepath"
	"strings"
)

type ReplyArtifact struct{ dir string }

func NewReplyArtifact(parent string) (*ReplyArtifact, error) {
	dir, e := os.MkdirTemp(parent, "otto-turn-")
	if e != nil {
		return nil, e
	}
	return &ReplyArtifact{dir: dir}, nil
}
func (r *ReplyArtifact) Path() string { return filepath.Join(r.dir, "reply.json") }
func (r *ReplyArtifact) Close() error { return os.RemoveAll(r.dir) }
func (r *ReplyArtifact) Prompt(prompt string) string {
	return fmt.Sprintf("%s\n\nOTTO FINAL REPLY: After ALL work and child agents are finished, write your complete final answer inside a JSON object with a nonempty string field `reply`. Write the COMPLETE JSON to %s first, then atomically rename it to %s as your FINAL action. Preserve the answer's formatting inside the JSON string. Do not publish the final file while work is pending. A chat reply alone does not complete this turn.", prompt, filepath.Join(r.dir, "reply.json.tmp"), r.Path())
}
func DecodeReply(text string) (string, bool) {
	raw, e := serdejson.ParseValue([]byte(text))
	if e != nil {
		return "", false
	}
	var value map[string]json.RawMessage
	if json.Unmarshal(raw, &value) != nil {
		return "", false
	}
	var reply string
	if json.Unmarshal(value["reply"], &reply) != nil || strings.TrimSpace(reply) == "" {
		return "", false
	}
	return reply, true
}
func FinalReplyText(text string) (string, bool) {
	if reply, ok := DecodeReply(text); ok {
		return reply, true
	}
	reply := strings.TrimSpace(text)
	return reply, reply != ""
}
func WantsReplyFile(provider string, skipPermissions bool) bool {
	return skipPermissions || provider != "claude" && provider != "codex"
}

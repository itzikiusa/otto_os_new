package vault

import (
	"context"
	"crypto/sha256"
	encHex "encoding/hex"
	"strings"

	"otto/internal/core"
)

const minProjectedNoteBody = 3 * 1024 * 1024

// NoteBodyProjector receives only the authorized Markdown body after the host
// has captured the note. It has no authority over paths, raw bytes or mutations.
type NoteBodyProjector func(context.Context, string) (NoteBodyProjection, error)

type NoteBodyProjection struct {
	Headings  []Heading      `json:"headings"`
	Links     []OutgoingLink `json:"links"`
	Tags      []string       `json:"tags"`
	WordCount uint64         `json:"word_count"`
}

func (e *Engine) prepareNoteRead(ctx context.Context, rel string, raw []byte) (PreparedNote, error) {
	project := e.options.ProjectNoteBody
	if project == nil || len(raw) < minProjectedNoteBody || len(raw) > MaxFTSBytes {
		return e.prep.bytes(ctx, rel, raw, 0)
	}
	done, err := e.prep.acquire(ctx, false)
	if err != nil {
		return PreparedNote{}, err
	}
	defer done()

	// The bytes are owned by this request. Keep them authoritative for the
	// returned view and derive the hash without a second file read.
	content := string(raw)
	parsed := parseNoteWithBody(content, func(body string) (NoteBodyProjection, bool) {
		if !eligibleProjectedNoteBody(body) || ctx.Err() != nil {
			return NoteBodyProjection{}, false
		}
		result, err := project(ctx, body)
		if err != nil || result.Headings == nil || result.Links == nil || result.Tags == nil ||
			result.WordCount > uint64(len(body)) {
			return NoteBodyProjection{}, false
		}
		e.options.Logger.DebugContext(ctx, "Vault note worker projected saved note", "operation", "plugin.vault.note_read.prepare")
		return result, true
	})
	if ctx.Err() != nil {
		return PreparedNote{}, core.Error{Kind: core.Conflict, Detail: "note indexing canceled"}
	}
	hash := sha256.Sum256(raw)
	return materializeNote(rel, content, parsed, int64(len(raw)), 0, encHex.EncodeToString(hash[:]), false), nil
}

// Match the source preview's ASCII and markup-density eligibility. The
// markdown and metadata size bounds are enforced separately at the transport.
func eligibleProjectedNoteBody(body string) bool {
	if len(body) < minProjectedNoteBody || len(body) > MaxFTSBytes {
		return false
	}
	for i := 0; i < len(body); i++ {
		if body[i] >= 128 {
			return false
		}
	}
	remaining := len(body) / 16
	for body != "" {
		line, tail, terminated := strings.Cut(body, "\n")
		if terminated {
			line = strings.TrimSuffix(line, "\r")
		}
		if strings.ContainsAny(line, "#[`%") {
			remaining -= len(line)
			if remaining < 0 {
				return false
			}
		}
		body = tail
	}
	return true
}

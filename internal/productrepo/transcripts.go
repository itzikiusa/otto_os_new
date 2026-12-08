package productrepo

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
	"strings"
	"unicode/utf8"
)

type ProductTranscript struct {
	ID        string          `json:"id"`
	StoryID   string          `json:"story_id"`
	Title     string          `json:"title"`
	Body      string          `json:"body"`
	CreatedBy string          `json:"created_by"`
	CreatedAt chronotime.Time `json:"created_at"`
}
type ProductTranscriptSummary struct {
	ID        string          `json:"id"`
	StoryID   string          `json:"story_id"`
	Title     string          `json:"title"`
	BodyBytes int64           `json:"body_bytes"`
	CreatedBy string          `json:"created_by"`
	CreatedAt chronotime.Time `json:"created_at"`
}
type ProductTranscriptPage[T any] struct {
	Items      []T     `json:"items"`
	NextCursor *string `json:"next_cursor"`
}
type ProductTranscriptMatch struct {
	ProductTranscriptSummary
	MatchCount uint64 `json:"match_count"`
}
type NewTranscript struct{ StoryID, Title, Body, CreatedBy string }

// TranscriptCounter optionally scans already authorized, natively folded text.
type TranscriptCounter func(ctx context.Context, text, needle string, budget uint64) (count uint64, ok bool)

const MaxTranscriptWorkerTextBytes = 1 << 20

const transcriptColumns = `id,story_id,title,body,created_by,created_at`

func scanTranscript(row rowScanner, label string) (v ProductTranscript, e error) {
	var at string
	e = row.Scan(&v.ID, &v.StoryID, &v.Title, &v.Body, &v.CreatedBy, &at)
	if e != nil {
		return v, dbError(label, e)
	}
	v.CreatedAt, e = timestamp(at)
	return
}
func (r *Repository) CreateTranscript(ctx context.Context, v NewTranscript) (ProductTranscript, error) {
	id := core.NewID()
	e := r.write(ctx, "create transcript", `INSERT INTO product_transcripts(id,story_id,title,body,created_by,created_at) VALUES(?,?,?,?,?,?)`, id, v.StoryID, v.Title, v.Body, v.CreatedBy, chronotime.Now().RFC3339())
	if e != nil {
		return ProductTranscript{}, e
	}
	return r.GetTranscript(ctx, id)
}
func (r *Repository) GetTranscript(ctx context.Context, id string) (ProductTranscript, error) {
	return scanTranscript(r.store.Reader.QueryRowContext(ctx, `SELECT `+transcriptColumns+` FROM product_transcripts WHERE id=?`, id), "get transcript")
}
func (r *Repository) ListTranscripts(ctx context.Context, story string) ([]ProductTranscript, error) {
	return queryList(ctx, r, "list transcripts", `SELECT `+transcriptColumns+` FROM product_transcripts WHERE story_id=? ORDER BY created_at DESC`, scanTranscript, story)
}
func (r *Repository) DeleteTranscript(ctx context.Context, id string) error {
	return r.write(ctx, "delete transcript", `DELETE FROM product_transcripts WHERE id=?`, id)
}
func (r *Repository) TranscriptStoryID(ctx context.Context, id string) (string, error) {
	var s string
	e := r.store.Reader.QueryRowContext(ctx, `SELECT story_id FROM product_transcripts WHERE id=?`, id).Scan(&s)
	if e != nil {
		return "", dbError("transcript owner", e)
	}
	return s, nil
}
func transcriptBoundary(cursor *string) ([]string, error) {
	if cursor == nil {
		return nil, nil
	}
	invalid := core.Error{Kind: core.Invalid, Detail: "invalid transcript cursor"}
	if len(*cursor) > 2048 {
		return nil, invalid
	}
	raw, e := hex.DecodeString(*cursor)
	if e != nil {
		return nil, invalid
	}
	two := 2
	clean, err := serdejson.ParseField(raw, serdejson.Field{Kind: serdejson.Array, FixedLength: &two, Element: &serdejson.Field{Kind: serdejson.String}})
	if err != nil {
		return nil, invalid
	}
	var values []string
	if json.Unmarshal(clean, &values) != nil || len(values) != 2 || values[1] == "" {
		return nil, invalid
	}
	if _, e = chronotime.ParseRFC3339(values[0]); e != nil {
		return nil, invalid
	}
	return values, nil
}
func transcriptCursor(at, id string) string {
	raw, _ := orderedjson.Marshal([]string{at, id})
	return hex.EncodeToString(raw)
}
func transcriptQuery(story string, limit uint64, boundary []string, body bool) (string, []any) {
	cols := `id,story_id,title,octet_length(body) AS body_bytes,created_by,created_at`
	if body {
		cols += `,body`
	}
	q := `SELECT ` + cols + ` FROM product_transcripts WHERE story_id=?`
	args := []any{story}
	if boundary != nil {
		q += ` AND(created_at,id)<(?,?)`
		args = append(args, boundary[0], boundary[1])
	}
	q += ` ORDER BY created_at DESC,id DESC LIMIT ?`
	args = append(args, int64(limit+1))
	return q, args
}
func clamp(v, low, high uint64) uint64 {
	if v < low {
		return low
	}
	if v > high {
		return high
	}
	return v
}
func (r *Repository) TranscriptSummaries(ctx context.Context, story string, limit uint64, cursor *string) (ProductTranscriptPage[ProductTranscriptSummary], error) {
	out := ProductTranscriptPage[ProductTranscriptSummary]{Items: []ProductTranscriptSummary{}}
	boundary, e := transcriptBoundary(cursor)
	if e != nil {
		return out, e
	}
	limit = clamp(limit, 1, 100)
	query, args := transcriptQuery(story, limit, boundary, false)
	rows, e := r.store.Reader.QueryContext(ctx, query, args...)
	if e != nil {
		return out, dbError("transcript summaries", e)
	}
	defer rows.Close()
	var last string
	for rows.Next() {
		var v ProductTranscriptSummary
		var at string
		if e = rows.Scan(&v.ID, &v.StoryID, &v.Title, &v.BodyBytes, &v.CreatedBy, &at); e != nil {
			return out, dbError("transcript summaries", e)
		}
		if uint64(len(out.Items)) == limit {
			out.NextCursor = &last
			break
		}
		v.CreatedAt, e = timestamp(at)
		if e != nil {
			return out, e
		}
		last = transcriptCursor(at, v.ID)
		out.Items = append(out.Items, v)
	}
	if e = rows.Err(); e != nil {
		return out, dbError("transcript summaries", e)
	}
	return out, nil
}
func (r *Repository) SearchTranscripts(ctx context.Context, story, needle string, limit, maxMatches uint64, cursor *string) (ProductTranscriptPage[ProductTranscriptMatch], error) {
	return r.SearchTranscriptsWithCounter(ctx, story, needle, limit, maxMatches, cursor, nil)
}

func (r *Repository) SearchTranscriptsWithCounter(ctx context.Context, story, needle string, limit, maxMatches uint64, cursor *string, counter TranscriptCounter) (ProductTranscriptPage[ProductTranscriptMatch], error) {
	out := ProductTranscriptPage[ProductTranscriptMatch]{Items: []ProductTranscriptMatch{}}
	boundary, e := transcriptBoundary(cursor)
	if e != nil {
		return out, e
	}
	limit = clamp(limit, 1, 100)
	maxMatches = clamp(maxMatches, 1, 5000)
	lower := cases.Lower(language.Und)
	needle = lower.String(needle)
	if needle == "" || len(needle) > 8192 {
		return out, core.Error{Kind: core.Invalid, Detail: "transcript search requires a nonempty query of at most 8192 bytes"}
	}
	query, args := transcriptQuery(story, limit, boundary, true)
	rows, e := r.store.Reader.QueryContext(ctx, query, args...)
	if e != nil {
		return out, dbError("search transcripts", e)
	}
	defer rows.Close()
	var scanned, found uint64
	var last string
	for rows.Next() {
		if scanned == limit || found == maxMatches {
			out.NextCursor = &last
			break
		}
		var v ProductTranscriptSummary
		var at, body string
		if e = rows.Scan(&v.ID, &v.StoryID, &v.Title, &v.BodyBytes, &v.CreatedBy, &at, &body); e != nil {
			return out, dbError("search transcripts", e)
		}
		last = transcriptCursor(at, v.ID)
		scanned++
		v.CreatedAt, e = timestamp(at)
		if e != nil {
			return out, e
		}
		title := v.Title
		if title == "" {
			title = "Untitled transcript"
		}
		text := lower.String(title + "\n" + body)
		budget := maxMatches - found
		var matches uint64
		var counted bool
		if counter != nil && len(text) <= MaxTranscriptWorkerTextBytes && utf8.ValidString(text) && utf8.ValidString(needle) {
			// A unary subprocess can start once per page. Native matching handles
			// the remaining rows and every unavailable or invalid reply.
			matches, counted = counter(ctx, text, needle, budget)
			counter = nil
			if err := ctx.Err(); err != nil {
				return out, err
			}
		}
		if !counted || matches > budget {
			matches = 0
			for remaining := text; matches < budget; {
				i := strings.Index(remaining, needle)
				if i < 0 {
					break
				}
				matches++
				remaining = remaining[i+len(needle):]
			}
		}
		if matches > 0 {
			found += matches
			out.Items = append(out.Items, ProductTranscriptMatch{ProductTranscriptSummary: v, MatchCount: matches})
		}
		if e = ctx.Err(); e != nil {
			return out, e
		}
	}
	if e = rows.Err(); e != nil {
		return out, dbError("search transcripts", e)
	}
	return out, nil
}

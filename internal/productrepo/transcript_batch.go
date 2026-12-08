package productrepo

import (
	"context"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"

	"otto/internal/core"
)

const (
	MaxTranscriptBatchRows     = 100
	MaxTranscriptBatchRowBytes = 4 << 20
	MaxTranscriptBatchBytes    = 8 << 20
)

// TranscriptBatchCounter counts a prefix of already-authorized complete rows.
// False discards the entire batch and leaves the ordinary source path in charge.
type TranscriptBatchCounter func(ctx context.Context, rows []string, needle string, budget uint64) ([]uint64, bool)

type transcriptBatchRow struct {
	summary ProductTranscriptSummary
	cursor  string
}

func (r *Repository) SearchTranscriptsWithBatch(ctx context.Context, story, needle string, limit, maxMatches uint64, cursor *string, prior TranscriptCounter, batch TranscriptBatchCounter) (ProductTranscriptPage[ProductTranscriptMatch], error) {
	fallback := func() (ProductTranscriptPage[ProductTranscriptMatch], error) {
		return r.SearchTranscriptsWithCounter(ctx, story, needle, limit, maxMatches, cursor, prior)
	}
	if batch == nil {
		return fallback()
	}
	out := ProductTranscriptPage[ProductTranscriptMatch]{Items: []ProductTranscriptMatch{}}
	boundary, err := transcriptBoundary(cursor)
	if err != nil {
		return out, err
	}
	lower := cases.Lower(language.Und)
	foldedNeedle := lower.String(needle)
	if foldedNeedle == "" || len(foldedNeedle) > 8192 {
		return out, core.Error{Kind: core.Invalid, Detail: "transcript search requires a nonempty query of at most 8192 bytes"}
	}
	if !utf8.ValidString(foldedNeedle) {
		return fallback()
	}
	rows, texts, hasMore, eligible, err := r.collectTranscriptBatch(ctx, story, clamp(limit, 1, MaxTranscriptBatchRows), boundary, lower.String)
	if err != nil {
		return out, err
	}
	if !eligible {
		return fallback()
	}
	if len(rows) == 0 {
		return out, nil
	}
	budget := clamp(maxMatches, 1, 5000)
	counts, counted := batch(ctx, texts, foldedNeedle, budget)
	if err := ctx.Err(); err != nil {
		return out, err
	}
	if !counted || !validTranscriptBatchCounts(counts, len(rows), budget) {
		return fallback()
	}
	for i, count := range counts {
		if count > 0 {
			out.Items = append(out.Items, ProductTranscriptMatch{ProductTranscriptSummary: rows[i].summary, MatchCount: count})
		}
	}
	if len(counts) < len(rows) || hasMore {
		last := rows[len(counts)-1].cursor
		out.NextCursor = &last
	}
	return out, nil
}

func (r *Repository) collectTranscriptBatch(ctx context.Context, story string, limit uint64, boundary []string, fold func(string) string) ([]transcriptBatchRow, []string, bool, bool, error) {
	query, args := transcriptQuery(story, limit, boundary, true)
	rows, err := r.store.Reader.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, nil, false, false, dbError("search transcripts", err)
	}
	defer rows.Close()
	batch := make([]transcriptBatchRow, 0, limit)
	texts := make([]string, 0, limit)
	remaining := MaxTranscriptBatchBytes
	for rows.Next() {
		if uint64(len(batch)) == limit {
			return batch, texts, true, true, nil
		}
		var row transcriptBatchRow
		v := &row.summary
		var at, body string
		if err := rows.Scan(&v.ID, &v.StoryID, &v.Title, &v.BodyBytes, &v.CreatedBy, &at, &body); err != nil {
			return nil, nil, false, false, dbError("search transcripts", err)
		}
		v.CreatedAt, err = timestamp(at)
		if err != nil {
			// The source may exhaust its budget before it reaches this row.
			return nil, nil, false, false, nil
		}
		title := v.Title
		if title == "" {
			title = "Untitled transcript"
		}
		if len(title) >= MaxTranscriptBatchRowBytes || len(body) >= MaxTranscriptBatchRowBytes-len(title) {
			return nil, nil, false, false, nil
		}
		text := fold(title + "\n" + body)
		if len(text) > MaxTranscriptBatchRowBytes || len(text) > remaining || !utf8.ValidString(text) {
			return nil, nil, false, false, nil
		}
		remaining -= len(text)
		row.cursor = transcriptCursor(at, v.ID)
		batch = append(batch, row)
		texts = append(texts, text)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, false, false, dbError("search transcripts", err)
	}
	return batch, texts, false, true, nil
}

func validTranscriptBatchCounts(counts []uint64, rows int, budget uint64) bool {
	if len(counts) == 0 || len(counts) > rows {
		return false
	}
	for _, count := range counts {
		if budget == 0 || count > budget {
			return false
		}
		budget -= count
	}
	return len(counts) == rows || budget == 0
}

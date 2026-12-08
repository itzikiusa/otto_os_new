// Package threadhistory projects a closed Thread's saved entities. Callers
// must authenticate and authorize the thread in the same read transaction.
package threadhistory

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"slices"

	"otto/internal/chronotime"
)

type Options struct {
	After      uint64
	TailTurns  *uint64
	BeforeTurn *uint32
	LimitTurns *uint64
	MaxLines   *uint64
	Compact    bool
	PlanOlder  TimelinePlanner
}

type snapshotResponse struct {
	Kind             string   `json:"kind"`
	SnapshotSequence uint64   `json:"snapshot_sequence"`
	Snapshot         snapshot `json:"snapshot"`
}

type eventsResponse struct {
	Kind         string            `json:"kind"`
	Events       []json.RawMessage `json:"events"`
	LastSequence uint64            `json:"last_sequence"`
}

type snapshot struct {
	ProviderSession json.RawMessage   `json:"provider_session"`
	ProviderThread  json.RawMessage   `json:"provider_thread"`
	Turns           []json.RawMessage `json:"turns"`
	TurnItems       []json.RawMessage `json:"turn_items"`
	RuntimeRequests []json.RawMessage `json:"runtime_requests"`
	Plans           []json.RawMessage `json:"plans"`
	QueuedPrompts   []QueuedPrompt    `json:"queued_prompts"`
	Commands        []json.RawMessage `json:"commands,omitempty"`
	MCPServers      []json.RawMessage `json:"mcp_servers,omitempty"`
	HasOlder        bool              `json:"has_older,omitempty"`
	OldestTurn      *uint32           `json:"oldest_turn_ordinal,omitempty"`
	OlderTurns      int               `json:"older_turns,omitempty"`
}

type savedEntity struct {
	ID        string          `json:"id"`
	TurnID    string          `json:"turn_id"`
	Ordinal   uint32          `json:"ordinal"`
	Status    string          `json:"status"`
	CreatedAt chronotime.Time `json:"created_at"`
	raw       json.RawMessage
}

type savedProjection struct {
	turns, requests, plans []savedEntity
	items                  []savedItem
	metadata               snapshot
}

const savedHistoryEntities = `SELECT kind, payload_json FROM agent_runtime_entities
	WHERE session_id = ? AND kind IN ('provider_session','provider_thread','queue','commands','mcp_servers','turn_item','turn','runtime_request','plan')
	ORDER BY sequence ASC`

// Read returns a cold snapshot or the empty at-cursor response. The saved
// projection has current entity values and no individual replay events.
func Read(ctx context.Context, tx *sql.Tx, id string, sequence uint64, opts Options) (any, error) {
	if opts.BeforeTurn == nil && opts.After >= sequence {
		return eventsResponse{Kind: "events", LastSequence: sequence, Events: []json.RawMessage{}}, nil
	}
	if opts.BeforeTurn == nil && opts.After > 0 {
		events, err := readContinuationEvents(ctx, tx, id, opts.After, sequence)
		if err != nil {
			return nil, err
		}
		if events != nil {
			return eventsResponse{Kind: "events", LastSequence: sequence, Events: events}, nil
		}
	}
	rows, err := tx.QueryContext(ctx, savedHistoryEntities, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var saved savedProjection
	for rows.Next() {
		var kind string
		var raw []byte
		if err := rows.Scan(&kind, &raw); err != nil {
			return nil, err
		}
		saved.add(kind, raw)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	selected, err := saved.selectPage(ctx, opts)
	if err != nil {
		return nil, err
	}
	return snapshotResponse{Kind: "snapshot", SnapshotSequence: sequence, Snapshot: selected}, nil
}

func (p *savedProjection) add(kind string, raw json.RawMessage) {
	switch kind {
	case "provider_session":
		p.metadata.ProviderSession = savedObject(raw)
	case "provider_thread":
		p.metadata.ProviderThread = savedObject(raw)
	case "queue":
		p.metadata.QueuedPrompts = SavedQueueSummaries(raw)
	case "commands":
		p.metadata.Commands = savedArray(raw)
	case "mcp_servers":
		p.metadata.MCPServers = savedArray(raw)
	case "turn_item":
		var item savedItem
		if json.Unmarshal(raw, &item) == nil && item.ID != "" && knownItemKind(item.Kind) {
			item.raw = raw
			p.items = append(p.items, item)
		}
	case "turn", "runtime_request", "plan":
		var row savedEntity
		if json.Unmarshal(raw, &row) != nil || row.ID == "" {
			return
		}
		row.raw = raw
		switch kind {
		case "turn":
			switch row.Status {
			case "pending", "running", "completed", "interrupted", "failed", "cancelled":
				p.turns = append(p.turns, row)
			}
		case "runtime_request":
			p.requests = append(p.requests, row)
		case "plan":
			p.plans = append(p.plans, row)
		}
	}
}

func savedObject(raw json.RawMessage) json.RawMessage {
	var object map[string]json.RawMessage
	if json.Unmarshal(raw, &object) != nil || object == nil {
		return nil
	}
	return raw
}

func savedArray(raw json.RawMessage) []json.RawMessage {
	var list []json.RawMessage
	if json.Unmarshal(raw, &list) != nil {
		return nil
	}
	return list
}

func (p *savedProjection) selectPage(ctx context.Context, opts Options) (snapshot, error) {
	if page, ok := p.tryTimeline(ctx, opts); ok {
		return p.materializePage(page)
	}
	slices.SortStableFunc(p.requests, func(a, b savedEntity) int { return a.CreatedAt.Compare(b.CreatedAt) })
	slices.SortStableFunc(p.plans, func(a, b savedEntity) int { return cmp.Compare(a.ID, b.ID) })

	history := historyRequest{
		TailTurns: opts.TailTurns, BeforeTurn: opts.BeforeTurn, LimitTurns: opts.LimitTurns,
		MaxLines: opts.MaxLines, Compact: opts.Compact,
		Turns: make([]historyTurn, 0, len(p.turns)), Items: make([]historyItem, 0, len(p.items)),
		Requests: make([]historyRequestRef, 0, len(p.requests)), Plans: make([]historyRequestRef, 0, len(p.plans)),
	}
	for _, row := range p.turns {
		history.Turns = append(history.Turns, historyTurn{ID: row.ID, Ordinal: row.Ordinal, Open: row.Status == "pending" || row.Status == "running"})
	}
	for _, row := range p.items {
		item := historyItem{ID: row.ID, Ordinal: row.Ordinal, TurnID: row.TurnID, ParentID: row.ParentID, Open: row.open()}
		if opts.Compact {
			item.Candidate = row.candidate()
		}
		if opts.MaxLines != nil {
			item.Lines = uint32(row.lines(opts.Compact))
		}
		history.Items = append(history.Items, item)
	}
	for _, row := range p.requests {
		history.Requests = append(history.Requests, historyRequestRef{TurnID: row.TurnID, Pending: row.Status == "pending"})
	}
	for _, row := range p.plans {
		history.Plans = append(history.Plans, historyRequestRef{TurnID: row.TurnID})
	}
	page, err := history.page()
	if err != nil {
		return snapshot{}, err
	}
	return p.materializePage(page)
}

func (p *savedProjection) materializePage(page historyPage) (snapshot, error) {
	var out snapshot
	if page.KeepMetadata {
		out = p.metadata
	}
	if out.QueuedPrompts == nil {
		out.QueuedPrompts = []QueuedPrompt{}
	}
	out.Turns = selectedEntities(p.turns, page.Turns)
	out.RuntimeRequests = selectedEntities(p.requests, page.Requests)
	out.Plans = selectedEntities(p.plans, page.Plans)
	out.TurnItems = make([]json.RawMessage, 0, len(page.Items))
	for _, item := range page.Items {
		raw, err := p.items[item.Index].render(item.Patch)
		if err != nil {
			return snapshot{}, err
		}
		out.TurnItems = append(out.TurnItems, raw)
	}
	out.OldestTurn, out.OlderTurns, out.HasOlder = page.OldestTurn, page.OlderTurns, page.OlderTurns != 0
	return out, nil
}

func selectedEntities(rows []savedEntity, indices []int) []json.RawMessage {
	out := make([]json.RawMessage, 0, len(indices))
	for _, idx := range indices {
		out = append(out, rows[idx].raw)
	}
	return out
}

// QueuedPrompt is the public queue summary used by events and snapshots.
type QueuedPrompt struct {
	ID          string          `json:"id"`
	Text        string          `json:"text"`
	Attachments uint32          `json:"attachments"`
	CreatedAt   chronotime.Time `json:"created_at"`
	Error       *string         `json:"error,omitempty"`
}

// SavedQueueSummaries projects persisted requests without inline attachment bytes or internal fields.
func SavedQueueSummaries(raw json.RawMessage) []QueuedPrompt {
	var records []struct {
		ID        string          `json:"id"`
		CreatedAt chronotime.Time `json:"created_at"`
		Error     *string         `json:"error"`
		Request   struct {
			Text   string            `json:"text"`
			Images []json.RawMessage `json:"images"`
			Files  []json.RawMessage `json:"files"`
		} `json:"req"`
	}
	if json.Unmarshal(raw, &records) != nil {
		return nil
	}
	out := make([]QueuedPrompt, 0, len(records))
	for _, q := range records {
		out = append(out, QueuedPrompt{
			ID: q.ID, Text: q.Request.Text, Attachments: uint32(min(uint64(len(q.Request.Images))+uint64(len(q.Request.Files)), 1<<32-1)),
			CreatedAt: q.CreatedAt, Error: q.Error,
		})
	}
	return out
}

// A predecessor snapshot has no journal. Return nil unless every requested
// sequence follows the cursor through the snapshot's durable watermark.
func readContinuationEvents(ctx context.Context, tx *sql.Tx, id string, after, sequence uint64) ([]json.RawMessage, error) {
	if sequence-after > 128 {
		return nil, nil
	}
	rows, err := tx.QueryContext(ctx, `SELECT sequence,payload_json FROM agent_runtime_entities
		WHERE session_id=? AND kind='go_runtime_event' AND sequence>? AND sequence<=? ORDER BY sequence`, id, after, sequence)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []json.RawMessage
	next := after + 1
	for rows.Next() {
		var current uint64
		var payload []byte
		if err = rows.Scan(&current, &payload); err != nil {
			return nil, err
		}
		if current != next || !json.Valid(payload) {
			return nil, nil
		}
		out = append(out, json.RawMessage(payload))
		next++
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if next != sequence+1 {
		return nil, nil
	}
	return out, nil
}

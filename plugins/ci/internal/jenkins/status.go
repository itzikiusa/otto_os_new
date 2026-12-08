package jenkins

import (
	"encoding/json"
	"strconv"
)

type queueEntry struct {
	ID           uint64  `json:"id"`
	Task         string  `json:"task"`
	Why          *string `json:"why,omitempty"`
	Blocked      bool    `json:"blocked"`
	Stuck        bool    `json:"stuck"`
	InQueueSince int64   `json:"in_queue_since"`
}

type queueState struct {
	queueEntry
	Cancelled   bool    `json:"cancelled"`
	BuildNumber *uint64 `json:"build_number,omitempty"`
}

type agent struct {
	Name               string   `json:"name"`
	Offline            bool     `json:"offline"`
	TemporarilyOffline bool     `json:"temporarily_offline"`
	OfflineReason      *string  `json:"offline_reason,omitempty"`
	Executors          uint64   `json:"executors"`
	Idle               bool     `json:"idle"`
	Labels             []string `json:"labels"`
}

type agentList struct {
	BusyExecutors  uint64  `json:"busy_executors"`
	TotalExecutors uint64  `json:"total_executors"`
	Agents         []agent `json:"agents"`
}

type status struct {
	Queue         []queueEntry `json:"queue"`
	Agents        agentList    `json:"agents"`
	SummaryOnly   bool         `json:"summary_only,omitempty"`
	QueueCount    int          `json:"queue_count"`
	AgentsOnline  int          `json:"agents_online"`
	AgentsTotal   int          `json:"agents_total"`
	QueueHasMore  *bool        `json:"queue_has_more,omitempty"`
	AgentsHasMore *bool        `json:"agents_has_more,omitempty"`
}

func object(value any) map[string]any {
	result, _ := value.(map[string]any)
	return result
}

func array(value any) []any {
	result, _ := value.([]any)
	return result
}

func boolean(value any) bool {
	result, _ := value.(bool)
	return result
}

func stringValue(value any) string {
	result, _ := value.(string)
	return result
}

func optionalString(value any) *string {
	if result, ok := value.(string); ok {
		return &result
	}
	return nil
}

func optionalUint(value any) *uint64 {
	if number, ok := value.(json.Number); ok {
		if result, err := strconv.ParseUint(number.String(), 10, 64); err == nil {
			return &result
		}
	}
	return nil
}

func uintValue(value any) uint64 {
	if result := optionalUint(value); result != nil {
		return *result
	}
	return 0
}

func intValue(value any) int64 {
	if number, ok := value.(json.Number); ok {
		if result, err := number.Int64(); err == nil {
			return result
		}
	}
	return 0
}

func queueItem(row map[string]any) queueEntry {
	return queueEntry{
		ID: uintValue(row["id"]), Task: stringValue(object(row["task"])["name"]), Why: optionalString(row["why"]),
		Blocked: boolean(row["blocked"]), Stuck: boolean(row["stuck"]), InQueueSince: intValue(row["inQueueSince"]),
	}
}

func node(row map[string]any) agent {
	labels := make([]string, 0)
	for _, value := range array(row["assignedLabels"]) {
		if label := optionalString(object(value)["name"]); label != nil {
			labels = append(labels, *label)
		}
	}
	reason := optionalString(row["offlineCauseReason"])
	if reason != nil && *reason == "" {
		reason = nil
	}
	return agent{
		Name: stringValue(row["displayName"]), Offline: boolean(row["offline"]),
		TemporarilyOffline: boolean(row["temporarilyOffline"]), OfflineReason: reason,
		Executors: uintValue(row["numExecutors"]), Idle: boolean(row["idle"]), Labels: labels,
	}
}

func page[T any](items []T, offset uint64, limit *uint64) ([]T, *bool) {
	if limit == nil {
		return items, nil
	}
	start := int(min(offset, uint64(len(items))))
	end := min(start+int(min(max(*limit, 1), 500)), len(items))
	more := end < len(items)
	return items[start:end], &more
}

func projectStatus(input Input) (status, error) {
	queue, err := decodeValue(input.Body)
	if err != nil {
		return status{}, err
	}
	agents, err := decodeValue(input.AgentsBody)
	if err != nil {
		return status{}, err
	}
	items := array(object(queue)["items"])
	nodes := array(object(agents)["computer"])
	out := status{
		Queue: []queueEntry{}, QueueCount: len(items), AgentsTotal: len(nodes),
		Agents: agentList{
			BusyExecutors:  uintValue(object(agents)["busyExecutors"]),
			TotalExecutors: uintValue(object(agents)["totalExecutors"]),
			Agents:         []agent{},
		},
		SummaryOnly: input.Operation == "status_summary",
	}
	for _, value := range nodes {
		row := object(value)
		if !boolean(row["offline"]) {
			out.AgentsOnline++
		}
		if !out.SummaryOnly {
			out.Agents.Agents = append(out.Agents.Agents, node(row))
		}
	}
	if !out.SummaryOnly {
		for _, value := range items {
			out.Queue = append(out.Queue, queueItem(object(value)))
		}
		out.Queue, out.QueueHasMore = page(out.Queue, input.QueueOffset, input.QueueLimit)
		out.Agents.Agents, out.AgentsHasMore = page(out.Agents.Agents, input.AgentOffset, input.AgentLimit)
	}
	return out, nil
}

package dbviewer

import (
	"crypto/sha256"
	"encoding/hex"
	"otto/internal/connectionsrepo"
	"otto/internal/dbdrivers/model"
)

const (
	MultiRunMaxTargets     = 50
	MultiRunMaxRuns        = 200
	MultiRunMaxValues      = 200
	MultiRunMaxConcurrency = 8
	MultiRunDefaultRows    = 500
	MultiRunMaxRows        = 10000
)

type MultiRunTarget struct {
	ConnectionID string  `json:"connection_id"`
	Node         *string `json:"node"`
	ClusterMode  string  `json:"cluster_mode"`
	ClusterName  *string `json:"cluster_name"`
}
type MultiRunSpec struct {
	Statement string           `json:"statement"`
	Targets   []MultiRunTarget `json:"targets"`
	Params    []MultiRunParam  `json:"params"`
	MaxRows   *uint64          `json:"max_rows"`
	TimeoutMS *uint64          `json:"timeout_ms"`
	Mask      *bool            `json:"mask"`
	ReadOnly  bool             `json:"read_only"`
}
type StartMultiRunRequest struct {
	MultiRunSpec
	Concurrency  *uint64 `json:"concurrency"`
	StopOnError  bool    `json:"stop_on_error"`
	ConfirmWrite bool    `json:"confirm_write"`
	PlanHash     *string `json:"plan_hash"`
}
type TargetCluster struct {
	Mode           string   `json:"mode"`
	Detected       *string  `json:"detected"`
	Source         string   `json:"source"`
	Candidates     []string `json:"candidates"`
	DatabaseEngine *string  `json:"database_engine"`
	Applied        *string  `json:"applied"`
	Note           *string  `json:"note"`
}
type PlannedTarget struct {
	Index          int                         `json:"index"`
	ConnectionID   string                      `json:"connection_id"`
	ConnectionName string                      `json:"connection_name"`
	Environment    connectionsrepo.Environment `json:"environment"`
	ReadOnly       bool                        `json:"read_only"`
	Guarded        bool                        `json:"guarded"`
	Node           *string                     `json:"node"`
	Label          string                      `json:"label"`
	Cluster        *TargetCluster              `json:"cluster,omitempty"`
}
type PlannedRun struct {
	Index          int          `json:"index"`
	Target         int          `json:"target"`
	Values         []ParamValue `json:"values"`
	Label          string       `json:"label"`
	Statement      string       `json:"statement"`
	OnCluster      []string     `json:"on_cluster,omitempty"`
	ClusterSkipped []string     `json:"cluster_skipped,omitempty"`
	IsWrite        bool         `json:"is_write"`
	NeedsConfirm   bool         `json:"needs_confirm"`
}
type MultiRunPlan struct {
	Engine       model.Engine    `json:"engine"`
	Placeholders []string        `json:"placeholders"`
	Targets      []PlannedTarget `json:"targets"`
	Runs         []PlannedRun    `json:"runs"`
	WriteCount   int             `json:"write_count"`
	NeedsConfirm bool            `json:"needs_confirm"`
	Warnings     []string        `json:"warnings"`
	PlanHash     string          `json:"plan_hash"`
}
type MultiRunSummary struct {
	Total     int `json:"total"`
	OK        int `json:"ok"`
	Failed    int `json:"failed"`
	Running   int `json:"running"`
	Pending   int `json:"pending"`
	Skipped   int `json:"skipped"`
	Cancelled int `json:"cancelled"`
}

func SummarizeMultiRun(statuses []string) MultiRunSummary {
	var s MultiRunSummary
	for _, status := range statuses {
		s.Total++
		switch status {
		case "ok":
			s.OK++
		case "failed":
			s.Failed++
		case "running":
			s.Running++
		case "pending":
			s.Pending++
		case "skipped":
			s.Skipped++
		case "cancelled":
			s.Cancelled++
		}
	}
	return s
}

type MultiRunItemView struct {
	Index            int          `json:"index"`
	Target           int          `json:"target"`
	Label            string       `json:"label"`
	Values           []ParamValue `json:"values"`
	StatementPreview string       `json:"statement_preview"`
	OnCluster        []string     `json:"on_cluster,omitempty"`
	IsWrite          bool         `json:"is_write"`
	Status           string       `json:"status"`
	DurationMS       *uint64      `json:"duration_ms,omitempty"`
	RowCount         *uint64      `json:"row_count,omitempty"`
	RowsAffected     *uint64      `json:"rows_affected,omitempty"`
	Message          *string      `json:"message,omitempty"`
	Error            *string      `json:"error,omitempty"`
	HasResult        bool         `json:"has_result"`
	ResultDropped    bool         `json:"result_dropped,omitempty"`
}
type MultiRunJobView struct {
	ID               string             `json:"id"`
	Status           string             `json:"status"`
	Engine           model.Engine       `json:"engine"`
	CreatedAt        string             `json:"created_at"`
	FinishedAt       *string            `json:"finished_at,omitempty"`
	Concurrency      int                `json:"concurrency"`
	StopOnError      bool               `json:"stop_on_error"`
	ReadOnly         bool               `json:"read_only"`
	StatementPreview string             `json:"statement_preview"`
	Summary          MultiRunSummary    `json:"summary"`
	Targets          []PlannedTarget    `json:"targets"`
	Items            []MultiRunItemView `json:"items"`
	Seq              uint64             `json:"seq"`
	Partial          bool               `json:"partial,omitempty"`
}
type MultiRunJobBrief struct {
	ID               string          `json:"id"`
	Status           string          `json:"status"`
	Engine           model.Engine    `json:"engine"`
	CreatedAt        string          `json:"created_at"`
	FinishedAt       *string         `json:"finished_at,omitempty"`
	StatementPreview string          `json:"statement_preview"`
	TargetCount      int             `json:"target_count"`
	Summary          MultiRunSummary `json:"summary"`
}
type MultiRunItemDetail struct {
	Item         MultiRunItemView   `json:"item"`
	ConnectionID string             `json:"connection_id"`
	Node         *string            `json:"node"`
	Statement    string             `json:"statement"`
	Result       *model.QueryResult `json:"result,omitempty"`
}

func MultiRunPlanHash(targets []PlannedTarget, runs []PlannedRun) string {
	hash := sha256.New()
	for _, run := range runs {
		target := targets[run.Target]
		hash.Write([]byte(target.ConnectionID))
		hash.Write([]byte{0})
		if target.Node != nil {
			hash.Write([]byte(*target.Node))
		}
		hash.Write([]byte{0})
		hash.Write([]byte(run.Statement))
		hash.Write([]byte{255})
	}
	return hex.EncodeToString(hash.Sum(nil)[:16])
}

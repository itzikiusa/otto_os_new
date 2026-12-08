package jenkins

import (
	"encoding/json"
	"math"
	"strings"
)

const maxJobs uint64 = 500

type buildSummary struct {
	Number     uint64  `json:"number"`
	Result     *string `json:"result"`
	Building   bool    `json:"building"`
	Timestamp  int64   `json:"timestamp"`
	DurationMS int64   `json:"duration_ms"`
}

func decodeBuild(data json.RawMessage) (buildSummary, error) {
	fields, err := typedObject(data, "number", "result", "building", "timestamp", "duration")
	if err != nil {
		return buildSummary{}, err
	}
	var build buildSummary
	for _, field := range []struct {
		name   string
		output any
	}{
		{"number", &build.Number},
		{"building", &build.Building},
		{"timestamp", &build.Timestamp},
		{"duration", &build.DurationMS},
	} {
		if err := decodeField(fields[field.name], field.output, field.name == "number"); err != nil {
			return buildSummary{}, err
		}
	}
	if err := decodeNullable(fields["result"], &build.Result); err != nil {
		return buildSummary{}, err
	}
	return build, nil
}

func projectBuilds(body string) ([]buildSummary, error) {
	fields, err := typedObject([]byte(body), "builds")
	if err != nil {
		return nil, err
	}
	var rows []json.RawMessage
	if err := decodeField(fields["builds"], &rows, false); err != nil {
		return nil, err
	}
	output := make([]buildSummary, len(rows))
	for i, row := range rows {
		build, err := decodeBuild(row)
		if err != nil {
			return nil, err
		}
		output[i] = build
	}
	return output, nil
}

type jobNode struct {
	Name               string        `json:"name"`
	FullName           string        `json:"full_name"`
	Kind               string        `json:"kind"`
	Class              string        `json:"class"`
	Color              *string       `json:"color,omitempty"`
	Children           *[]jobNode    `json:"children,omitempty"`
	ChildrenHasMore    bool          `json:"children_has_more,omitempty"`
	ChildrenNextOffset *uint64       `json:"children_next_offset,omitempty"`
	LastBuild          *buildSummary `json:"last_build,omitempty"`
}

type jobPage struct {
	Jobs       []jobNode `json:"jobs"`
	HasMore    bool      `json:"has_more,omitempty"`
	NextOffset *uint64   `json:"next_offset,omitempty"`
}

func jobKind(class string) string {
	switch class {
	case "com.cloudbees.hudson.plugins.folder.Folder":
		return "folder"
	case "org.jenkinsci.plugins.workflow.multibranch.WorkflowMultiBranchProject":
		return "multibranch"
	case "jenkins.branch.OrganizationFolder":
		return "org_folder"
	case "org.jenkinsci.plugins.workflow.job.WorkflowJob":
		return "pipeline"
	case "hudson.model.FreeStyleProject":
		return "freestyle"
	default:
		return "other"
	}
}

func parseJob(data json.RawMessage, parent string) (jobNode, error) {
	fields, err := typedObject(data, "name", "_class", "color", "jobs", "lastBuild")
	if err != nil {
		return jobNode{}, err
	}
	var job jobNode
	if err := decodeField(fields["name"], &job.Name, true); err != nil {
		return jobNode{}, err
	}
	if err := decodeField(fields["_class"], &job.Class, false); err != nil {
		return jobNode{}, err
	}
	if err := decodeNullable(fields["color"], &job.Color); err != nil {
		return jobNode{}, err
	}
	job.FullName = job.Name
	if parent != "" {
		job.FullName = parent + "/" + job.Name
	}
	job.Kind = jobKind(job.Class)
	if raw := fields["lastBuild"]; len(raw) != 0 && string(raw) != "null" {
		build, err := decodeBuild(raw)
		if err != nil {
			return jobNode{}, err
		}
		job.LastBuild = &build
	}
	var rows []json.RawMessage
	if err := decodeNullable(fields["jobs"], &rows); err != nil {
		return jobNode{}, err
	}
	if rows != nil {
		page, err := projectJobs(rows, job.FullName, 0, maxJobs)
		if err != nil {
			return jobNode{}, err
		}
		job.Children, job.ChildrenHasMore, job.ChildrenNextOffset = &page.Jobs, page.HasMore, page.NextOffset
	}
	return job, nil
}

func projectJobs(rows []json.RawMessage, parent string, offset, limit uint64) (jobPage, error) {
	hasMore := uint64(len(rows)) > limit
	result := jobPage{Jobs: make([]jobNode, 0, min(uint64(len(rows)), limit)), HasMore: hasMore}
	if hasMore {
		next := offset + min(limit, math.MaxUint64-offset)
		result.NextOffset = &next
	}
	for i, row := range rows {
		job, err := parseJob(row, parent)
		if err != nil {
			return jobPage{}, err
		}
		if uint64(i) < limit {
			result.Jobs = append(result.Jobs, job)
		}
	}
	return result, nil
}

func projectJobPage(input Input) (jobPage, error) {
	fields, err := typedObject([]byte(input.Body), "jobs")
	if err != nil {
		return jobPage{}, err
	}
	var rows []json.RawMessage
	if err := decodeField(fields["jobs"], &rows, false); err != nil {
		return jobPage{}, err
	}
	return projectJobs(rows, strings.Trim(input.Parent, "/"), input.Offset, min(max(input.Limit, 1), maxJobs))
}

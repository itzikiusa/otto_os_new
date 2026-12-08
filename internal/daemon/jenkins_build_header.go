package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"

	"otto/internal/core"
	"otto/internal/redact"
	"otto/internal/serdejson"
	"otto/internal/spa"
	"otto/internal/telemetry"
)

const jenkinsBuildHeaderTree = "number,result,building,timestamp,duration,estimatedDuration,displayName," +
	"actions[_class,causes[shortDescription],parameters[_class,name,value],lastBuiltRevision[SHA1,branch[name]]]"
const jenkinsBuildCountsTree = "failCount,passCount,skipCount"

type jenkinsHeaderParameter struct {
	Name   string          `json:"name"`
	Value  json.RawMessage `json:"value,omitempty"`
	Secret bool            `json:"secret"`
}

type jenkinsHeaderDetail struct {
	Number            uint64                   `json:"number"`
	Result            *string                  `json:"result"`
	Building          bool                     `json:"building"`
	Timestamp         int64                    `json:"timestamp"`
	DurationMS        int64                    `json:"duration_ms"`
	DisplayName       string                   `json:"display_name"`
	EstimatedDuration int64                    `json:"estimated_duration_ms"`
	Causes            []string                 `json:"causes"`
	Parameters        []jenkinsHeaderParameter `json:"parameters"`
	Revision          *string                  `json:"revision,omitempty"`
	Branch            *string                  `json:"branch,omitempty"`
	Changes           []json.RawMessage        `json:"changes"`
	Artifacts         []json.RawMessage        `json:"artifacts"`
	ExtrasLoaded      bool                     `json:"extras_loaded"`
}

type jenkinsHeaderCounts struct {
	Passed          uint64            `json:"passed"`
	Failed          uint64            `json:"failed"`
	Skipped         uint64            `json:"skipped"`
	Failures        []json.RawMessage `json:"failures"`
	FailuresLoaded  *bool             `json:"failures_loaded,omitempty"`
	NextSuiteOffset *int              `json:"next_suite_offset,omitempty"`
}

type jenkinsHeaderView struct {
	Detail      jenkinsHeaderDetail  `json:"detail"`
	Stages      json.RawMessage      `json:"stages"`
	Tests       *jenkinsHeaderCounts `json:"tests"`
	StagesError *string              `json:"stages_error,omitempty"`
	TestsError  *string              `json:"tests_error,omitempty"`
}

func (h *jenkinsReadHost) readBuildHeader(ctx context.Context, remote jenkinsReadTarget, auth jenkinsReadCredentials,
	worker spa.VerifiedFirstPartyWorker, q jenkinsBuildRead,
) (jenkinsHeaderView, error) {
	stages := make(chan jenkinsStagesRead, 1)
	go func() {
		stages <- h.readQualifiedBuildStages(ctx, remote, auth, worker, q)
	}()
	path := q.jobPath + strconv.FormatUint(q.number, 10) + "/"
	type testCountsResult struct {
		counts *jenkinsHeaderCounts
		err    error
	}
	var tests chan testCountsResult
	if q.tests != "none" {
		tests = make(chan testCountsResult, 1)
		go func() {
			counts, err := telemetry.MeasureResult(ctx, "jenkins.test_counts", func(ctx context.Context) (*jenkinsHeaderCounts, error) {
				return remote.buildHeaderCounts(ctx, auth, path)
			})
			tests <- testCountsResult{counts, err}
		}()
	}

	detail, err := telemetry.MeasureResult(ctx, "jenkins.build_header", func(ctx context.Context) (jenkinsHeaderDetail, error) {
		body, err := remote.get(ctx, remote.jobURL(path+"api/json", jenkinsBuildHeaderTree), auth, "build header")
		if err != nil {
			return jenkinsHeaderDetail{}, err
		}
		return parseJenkinsHeaderDetail(body, auth.token)
	})
	stage := <-stages
	view := jenkinsHeaderView{Detail: detail, Stages: stage.Stages, StagesError: stage.StagesError}
	if tests != nil {
		result := <-tests
		view.Tests = result.counts
		if result.err != nil {
			message := jenkinsReadErrorDetail(result.err)
			view.TestsError = &message
		}
	}
	return view, err
}

func parseJenkinsHeaderDetail(body []byte, token string) (jenkinsHeaderDetail, error) {
	var out jenkinsHeaderDetail
	valid, err := serdejson.ParseValue(body)
	if err != nil {
		return out, core.Error{Kind: core.Upstream, Detail: "Jenkins answered the build header with unexpected JSON."}
	}
	row := jenkinsJSONObject(valid)
	out.Number = jenkinsScalar[uint64](row["number"])
	out.Result = jenkinsScalar[*string](row["result"])
	out.Building = jenkinsScalar[bool](row["building"])
	out.Timestamp = jenkinsScalar[int64](row["timestamp"])
	out.DurationMS = jenkinsScalar[int64](row["duration"])
	out.EstimatedDuration = jenkinsScalar[int64](row["estimatedDuration"])
	out.DisplayName = jenkinsJSONString(row["displayName"])
	out.Causes, out.Parameters = []string{}, []jenkinsHeaderParameter{}
	out.Changes, out.Artifacts = []json.RawMessage{}, []json.RawMessage{}
	for _, action := range jenkinsJSONArray(row["actions"]) {
		a := jenkinsJSONObject(action)
		for _, cause := range jenkinsJSONArray(a["causes"]) {
			out.Causes = append(out.Causes, jenkinsJSONString(jenkinsJSONObject(cause)["shortDescription"]))
		}
		for _, parameter := range jenkinsJSONArray(a["parameters"]) {
			p := jenkinsJSONObject(parameter)
			value := jenkinsHeaderParameter{
				Name: jenkinsJSONString(p["name"]), Secret: strings.Contains(jenkinsJSONString(p["_class"]), "Password"),
			}
			if !value.Secret && len(p["value"]) != 0 {
				value.Value = redactJenkinsHeaderParameter(p["value"], token)
			}
			out.Parameters = append(out.Parameters, value)
		}
		if raw, present := a["lastBuiltRevision"]; present {
			r := jenkinsJSONObject(raw)
			out.Revision, out.Branch = jenkinsScalar[*string](r["SHA1"]), nil
			if branches := jenkinsJSONArray(r["branch"]); len(branches) != 0 {
				label := jenkinsJSONString(jenkinsJSONObject(branches[0])["name"])
				out.Branch = &label
			}
		}
	}
	return out, nil
}

func jenkinsScalar[T any](raw json.RawMessage) T {
	var out T
	if json.Unmarshal(raw, &out) != nil {
		var zero T
		return zero
	}
	return out
}

func (remote jenkinsReadTarget) buildHeaderCounts(ctx context.Context, auth jenkinsReadCredentials, path string) (*jenkinsHeaderCounts, error) {
	body, err := remote.get(ctx, remote.jobURL(path+"testReport/api/json", jenkinsBuildCountsTree), auth, "test counts")
	var problem core.Error
	if errors.As(err, &problem) && problem.Kind == core.NotFound {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	counts := &jenkinsHeaderCounts{Failures: []json.RawMessage{}}
	fields, ok := uniqueSavedPlanObject(body)
	invalid := core.Error{Kind: core.Upstream, Detail: "Jenkins answered the test counts with unexpected JSON."}
	if !ok {
		return nil, invalid
	}
	for name, dest := range map[string]*uint64{
		"passCount": &counts.Passed, "failCount": &counts.Failed, "skipCount": &counts.Skipped,
	} {
		if value, found := fields[name]; found {
			if serdejson.ValidateUnsigned(value, 64, "u64") != nil || json.Unmarshal(value, dest) != nil {
				return nil, invalid
			}
		}
	}
	if counts.Failed > 0 {
		loaded, offset := false, 0
		counts.FailuresLoaded, counts.NextSuiteOffset = &loaded, &offset
	}
	return counts, nil
}

var jenkinsHeaderSecretAssignment = regexp.MustCompile(`(?i)(^|[^[:alnum:]_])([[:alnum:]_.-]*(?:password|passwd|pwd|secret|token|api[_-]?key|access[_-]?key|credential)[[:alnum:]_.-]*["']?[ \t]*[:=][ \t]*)(?:\[redacted\]|"(?:\\.|[^"\\\n])*"|'[^'\n]*'|[^ \t\r\n,;}\]]+)`)
var jenkinsHeaderSecretLine = regexp.MustCompile(`(?i)(\b(?:authorization|proxy-authorization|cookie|set-cookie)[ \t]*[:=][ \t]*)[^\r\n]+`)
var jenkinsHeaderDSN = regexp.MustCompile(`(?i)(\b[a-z][a-z0-9+.-]*://[^/@:\s]+:)[^@/\s]+(@)`)

func redactJenkinsHeaderParameter(raw json.RawMessage, token string) json.RawMessage {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var input any
	if decoder.Decode(&input) != nil {
		return nil
	}
	result := redactJenkinsHeaderData(redact.RedactJSON(input).Value, token, 0)
	output, _ := json.Marshal(result)
	return output
}

func redactJenkinsHeaderData(input any, token string, depth int) any {
	switch data := input.(type) {
	case string:
		trimmed := strings.TrimSpace(data)
		if depth < 8 && len(trimmed) > 0 && len(trimmed) <= 1<<20 &&
			(trimmed[0] == '{' || trimmed[0] == '[' || trimmed[0] == '"') {
			known := json.NewDecoder(strings.NewReader(trimmed))
			known.UseNumber()
			var document any
			if json.Valid([]byte(trimmed)) && known.Decode(&document) == nil {
				redacted := redactJenkinsHeaderData(redact.RedactJSON(document).Value, token, depth+1)
				before, _ := json.Marshal(document)
				after, _ := json.Marshal(redacted)
				if !bytes.Equal(before, after) {
					return string(after)
				}
			}
		}
		if depth < 8 && strings.Contains(data, `\"`) {
			data = redactJenkinsQuotedParameters(data, token, depth)
		}
		if token != "" {
			data = strings.ReplaceAll(data, token, "[redacted]")
		}
		data = redact.RedactText(data).Value
		data = jenkinsHeaderSecretLine.ReplaceAllString(data, "${1}[redacted]")
		data = jenkinsHeaderSecretAssignment.ReplaceAllString(data, "${1}${2}[redacted]")
		return jenkinsHeaderDSN.ReplaceAllString(data, "${1}[redacted]${2}")
	case []any:
		for i, child := range data {
			data[i] = redactJenkinsHeaderData(child, token, depth)
		}
	case map[string]any:
		for key, child := range data {
			if _, text := child.(string); text && strings.EqualFold(key, "pwd") {
				data[key] = "[redacted]"
			} else {
				data[key] = redactJenkinsHeaderData(child, token, depth)
			}
		}
	}
	return input
}

// Decode escaped JSON string literals before scanning their assignments. This
// keeps inner quoted values intact during the scan and preserves other text.
func redactJenkinsQuotedParameters(text string, token string, depth int) string {
	var output strings.Builder
	copied := 0
	for i := 0; i < len(text); {
		j := strings.IndexByte(text[i:], '"')
		if j < 0 {
			break
		}
		start := i + j
		i = start + 1
		nested := false
		for i < len(text) && text[i] != '"' && text[i] != '\n' {
			if text[i] == '\\' && i+1 < len(text) {
				nested = nested || text[i+1] == '"'
				i++
			}
			i++
		}
		if i >= len(text) || text[i] != '"' {
			continue
		}
		i++
		if !nested {
			continue
		}
		var payload string
		if json.Unmarshal([]byte(text[start:i]), &payload) != nil {
			continue
		}
		clean, _ := redactJenkinsHeaderData(payload, token, depth+1).(string)
		if clean != payload {
			encoded, _ := json.Marshal(clean)
			output.WriteString(text[copied:start])
			output.Write(encoded)
			copied = i
		}
	}
	if copied == 0 {
		return text
	}
	output.WriteString(text[copied:])
	return output.String()
}

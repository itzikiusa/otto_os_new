package transcript

import (
	"fmt"
	"path/filepath"
	"strings"
)

var AgyHomeConversationRelativeDirs = []string{".gemini/antigravity/conversations", ".gemini/antigravity-cli/conversations", ".gemini/antigravity-ide/conversations", ".gemini/antigravity-backup/conversations", ".gemini/antigravity-acp/conversations", ".config/antigravity/conversations"}

func DefaultAgyConversationDirs(home string) []string {
	out := make([]string, len(AgyHomeConversationRelativeDirs))
	for i, path := range AgyHomeConversationRelativeDirs {
		out[i] = filepath.Join(home, path)
	}
	return out
}

type AgyUsageRecord struct {
	Key                    string      `json:"key"`
	DedupKey               string      `json:"dedup_key"`
	Aliases                []string    `json:"aliases"`
	SessionID              string      `json:"session_id"`
	ParentSessionID        *string     `json:"parent_session_id"`
	RootSessionID          *string     `json:"root_session_id"`
	WorkspaceCWD           *string     `json:"workspace_cwd"`
	Timestamp              string      `json:"timestamp"`
	TimestampMS            int64       `json:"timestamp_ms"`
	Model                  string      `json:"model"`
	InputTokens            uint64      `json:"input_tokens"`
	OutputTokens           uint64      `json:"output_tokens"`
	CompletionOutputTokens uint64      `json:"completion_output_tokens"`
	CacheReadTokens        uint64      `json:"cache_read_tokens"`
	CacheWriteTokens       uint64      `json:"cache_write_tokens"`
	Usage                  ParsedUsage `json:"usage"`
	ReasoningTokens        uint64      `json:"reasoning_tokens"`
}

func (r AgyUsageRecord) TotalTokensWithReasoning() uint64 {
	return r.Usage.Input + r.Usage.Output + r.Usage.CacheRead + r.Usage.CacheWrite
}

type AgyTrajectoryLineage struct {
	ParentConversationID *string `json:"parent_conversation_id"`
	RootConversationID   *string `json:"root_conversation_id"`
	WorkspaceCWD         *string `json:"workspace_cwd"`
	TimestampMS          *int64  `json:"timestamp_ms"`
}

func ParseAgyTrajectoryMetadata(blobs [][]byte) AgyTrajectoryLineage {
	out := AgyTrajectoryLineage{}
	for _, blob := range blobs {
		eachProto(blob, func(f protoField) {
			if f.kind != 2 {
				return
			}
			switch f.number {
			case 2:
				if t := parseProtoTimestampMS(f.data); t != nil {
					out.TimestampMS = t
				}
			case 5:
				if text := protoText(f.data); text != nil {
					out.ParentConversationID = text
				}
			case 10:
				if text := protoText(f.data); text != nil {
					out.RootConversationID = text
				}
			case 7:
				if out.WorkspaceCWD == nil {
					if text := protoText(f.data); text != nil && strings.HasPrefix(*text, "file://") {
						path := strings.TrimPrefix(*text, "file://")
						if path != "" {
							out.WorkspaceCWD = &path
						}
					}
				}
			}
		})
	}
	return out
}
func ParseAgyTrajectoryLineage(blobs [][]byte) (*string, *string) {
	metadata := ParseAgyTrajectoryMetadata(blobs)
	return metadata.ParentConversationID, metadata.RootConversationID
}

type AgyBlobRow struct {
	Index int64
	Data  []byte
}
type AgyParseSeed struct {
	FallbackModel        *string
	FirstStepTimestampMS *int64
}
type usageCandidate struct {
	sourceTag                                                   string
	timestamp                                                   *int64
	model                                                       *string
	input, output, completion, reasoning, cacheRead, cacheWrite uint64
	keys                                                        []string
}

func candidateFrom(u rawBotUsage, tag string, ts *int64, model *string, keys []string) usageCandidate {
	resolved := u.resolvedModel()
	if resolved == nil {
		resolved = copyPtr(model)
	}
	return usageCandidate{sourceTag: tag, timestamp: copyPtr(ts), model: resolved, input: u.input, output: u.output(), completion: u.completionOnly(), reasoning: u.reasoning, cacheRead: u.cacheRead, cacheWrite: u.cacheWrite, keys: keys}
}
func ParseAgyConversationBlobs(sessionID string, trajectory [][]byte, generations, steps []AgyBlobRow) []AgyUsageRecord {
	return ParseAgyConversationBlobsFrom(sessionID, trajectory, generations, steps, &AgyParseSeed{})
}
func ParseAgyConversationBlobsFrom(sessionID string, trajectory [][]byte, generations, steps []AgyBlobRow, seed *AgyParseSeed) []AgyUsageRecord {
	out := []AgyUsageRecord{}
	if len(generations) == 0 && len(steps) == 0 {
		return out
	}
	meta := ParseAgyTrajectoryMetadata(trajectory)
	candidates := []usageCandidate{}
	fallback := copyPtr(seed.FallbackModel)
	for _, row := range generations {
		eachProto(row.Data, func(f protoField) {
			if f.number == 1 && f.kind == 2 {
				parseChatModelMetadata(row.Index, f.data, &fallback, &candidates)
			}
		})
	}
	firstStep := copyPtr(seed.FirstStepTimestampMS)
	for _, row := range steps {
		parseStepMetadata(row.Index, row.Data, fallback, &firstStep, &candidates)
	}
	seed.FallbackModel = copyPtr(fallback)
	seed.FirstStepTimestampMS = copyPtr(firstStep)
	fallbackTS := firstStep
	if fallbackTS == nil {
		fallbackTS = meta.TimestampMS
	}
	keyToMerged := map[string]int{}
	merged := []usageCandidate{}
	sourceTags := [][]string{}
	for _, cand := range candidates {
		existing := -1
		for _, key := range cand.keys {
			if index, ok := keyToMerged[key]; ok {
				existing = index
				break
			}
		}
		if existing >= 0 {
			old := &merged[existing]
			if old.timestamp == nil && cand.timestamp != nil {
				old.timestamp = cand.timestamp
			}
			if old.model == nil && cand.model != nil {
				old.model = cand.model
			}
			old.input = max(old.input, cand.input)
			old.output = max(old.output, cand.output)
			old.completion = max(old.completion, cand.completion)
			old.reasoning = max(old.reasoning, cand.reasoning)
			old.cacheRead = max(old.cacheRead, cand.cacheRead)
			old.cacheWrite = max(old.cacheWrite, cand.cacheWrite)
			sourceTags[existing] = appendUnique(sourceTags[existing], cand.sourceTag)
			for _, key := range cand.keys {
				old.keys = appendUnique(old.keys, key)
				keyToMerged[key] = existing
			}
		} else {
			index := len(merged)
			for _, key := range cand.keys {
				keyToMerged[key] = index
			}
			sourceTags = append(sourceTags, []string{cand.sourceTag})
			merged = append(merged, cand)
		}
	}
	defaultModel := "unknown"
	if fallback != nil {
		defaultModel = *fallback
	}
	for i, cand := range merged {
		ts := cand.timestamp
		if ts == nil {
			ts = fallbackTS
		}
		if ts == nil {
			continue
		}
		model := defaultModel
		if cand.model != nil {
			model = *cand.model
		}
		primary := cand.sourceTag
		if len(sourceTags[i]) > 0 {
			primary = sourceTags[i][0]
		}
		for _, tag := range sourceTags[i] {
			if strings.HasPrefix(tag, "step:") {
				primary = tag
				break
			}
		}
		dedup := "agy:" + sessionID + ":" + primary
		aliases := []string{dedup}
		for _, tag := range sourceTags[i] {
			aliases = appendUnique(aliases, "agy:"+sessionID+":"+tag)
		}
		for _, key := range cand.keys {
			aliases = appendUnique(aliases, "agy:"+sessionID+":"+key)
		}
		out = append(out, AgyUsageRecord{Key: dedup, DedupKey: dedup, Aliases: aliases, SessionID: sessionID, ParentSessionID: copyPtr(meta.ParentConversationID), RootSessionID: copyPtr(meta.RootConversationID), WorkspaceCWD: copyPtr(meta.WorkspaceCWD), Timestamp: FormatRFC3339Millis(*ts), TimestampMS: *ts, Model: model, InputTokens: cand.input, OutputTokens: cand.output, CompletionOutputTokens: cand.completion, CacheReadTokens: cand.cacheRead, CacheWriteTokens: cand.cacheWrite, ReasoningTokens: cand.reasoning, Usage: ParsedUsage{Model: model, Input: cand.input, Output: cand.output, CacheRead: cand.cacheRead, CacheWrite: cand.cacheWrite}})
	}
	return out
}
func appendUnique(values []string, value string) []string {
	for _, existing := range values {
		if value == existing {
			return values
		}
	}
	return append(values, value)
}
func NormalizeAgyModel(raw string) *string {
	lower := strings.TrimSpace(raw)
	lower = strings.Map(func(c rune) rune {
		if c >= 'A' && c <= 'Z' {
			return c + 32
		}
		return c
	}, lower)
	if lower == "" {
		return nil
	}
	if value, ok := agyModelAliases[lower]; ok {
		return &value
	}
	value := strings.ReplaceAll(lower, " ", "-")
	return &value
}
func NormalizeAgyModelEnum(code uint64) *string {
	var model string
	switch code {
	case 0:
		return nil
	case 246:
		model = "gemini-2.5-pro"
	case 281, 282:
		model = "claude-4-sonnet"
	case 290, 291:
		model = "claude-4-opus"
	case 312:
		model = "gemini-2.5-flash"
	case 313, 329:
		model = "gemini-2.5-flash-thinking"
	case 330:
		model = "gemini-2.5-flash-lite"
	case 333, 334:
		model = "claude-4.5-sonnet"
	case 340, 341:
		model = "claude-4.5-haiku"
	case 342:
		model = "gpt-oss-120b-medium"
	case 1050:
		model = "gemini-3.1-flash-lite"
	case 1071:
		model = "gemini-3.6-flash-high"
	case 1072:
		model = "gemini-3.6-flash-medium"
	case 1073:
		model = "gemini-3.6-flash-low"
	case 1298:
		model = "gemini-3.7-flash-high"
	case 1299:
		model = "gemini-3.7-flash-medium"
	case 1300:
		model = "gemini-3.7-flash-low"
	case 1318:
		model = "gemini-3.8-flash-high"
	case 1319:
		model = "gemini-3.8-flash-medium"
	case 1320:
		model = "gemini-3.8-flash-low"
	case 1417, 1418, 1419:
		model = "gemini-4-argon"
	default:
		if code >= 1000 {
			return NormalizeAgyModel(fmt.Sprintf("model_placeholder_m%d", code-1000))
		}
		model = fmt.Sprintf("antigravity-model-%d", code)
	}
	return &model
}

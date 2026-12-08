package orchestrator

import "otto/internal/transcript"

// These compatibility helpers intentionally share the single native Claude
// parser with managed agent-run and the conversation viewer.
func CompletedTurnText(jsonl string) *string  { return transcript.ScanClaude(jsonl).LastTurnText }
func CompletedTurnCount(jsonl string) uint64  { return transcript.ScanClaude(jsonl).CompletedTurns }
func LastUserText(jsonl string) *string       { return transcript.ScanClaude(jsonl).LastUserText }
func TranscriptAPIError(jsonl string) *string { return transcript.ScanClaude(jsonl).APIError }

package model

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"
)

const MaxSafeJSONInteger int64 = 9007199254740991
const MaxCellChars = 1048576
const ResultByteBudget uint64 = 32 * 1024 * 1024
const LeftoverDrainRows = 4
const BufferedExportRowCap uint64 = 100000

func I64ToJSON(n int64) any {
	if n >= -MaxSafeJSONInteger && n <= MaxSafeJSONInteger {
		return n
	}
	return strconv.FormatInt(n, 10)
}
func U64ToJSON(n uint64) any {
	if n <= uint64(MaxSafeJSONInteger) {
		return n
	}
	return strconv.FormatUint(n, 10)
}

type ByteBudget struct{ used, limit uint64 }

func NewByteBudget(limit uint64) *ByteBudget { return &ByteBudget{limit: limit} }
func DefaultByteBudget() *ByteBudget         { return NewByteBudget(ResultByteBudget) }
func (b *ByteBudget) Charge(bytes uint64) bool {
	if bytes > math.MaxUint64-b.used {
		b.used = math.MaxUint64
	} else {
		b.used += bytes
	}
	return b.used <= b.limit
}
func (b *ByteBudget) Used() uint64 { return b.used }
func ApproxJSONLen(v any) uint64 {
	switch x := v.(type) {
	case nil:
		return 4
	case bool:
		return 5
	case string:
		return uint64(len(x) + 2)
	case []any:
		n := uint64(2)
		for _, v := range x {
			n += ApproxJSONLen(v) + 1
		}
		return n
	case map[string]any:
		n := uint64(2)
		for k, v := range x {
			n += uint64(len(k)+4) + ApproxJSONLen(v)
		}
		return n
	case json.RawMessage:
		return uint64(len(x))
	default:
		return 12
	}
}
func CapCell(v any) any { out, _ := CapCellTracked(v); return out }
func CapCellTracked(v any) (any, bool) {
	switch x := v.(type) {
	case string:
		r := []rune(x)
		if len(r) > MaxCellChars {
			return string(r[:MaxCellChars]) + "…[truncated " + strconv.Itoa(len(r)-MaxCellChars) + " chars]", true
		}
		return v, false
	case []any:
		out := make([]any, len(x))
		clipped := false
		for i, v := range x {
			var c bool
			out[i], c = CapCellTracked(v)
			clipped = clipped || c
		}
		return out, clipped
	case map[string]any:
		out := make(map[string]any, len(x))
		clipped := false
		for k, v := range x {
			var c bool
			out[k], c = CapCellTracked(v)
			clipped = clipped || c
		}
		return out, clipped
	default:
		return v, false
	}
}
func FoldBatchResults(results []QueryResult) QueryResult {
	if len(results) == 0 {
		return EmptyResult()
	}
	r := results[0]
	r.MoreResults = results[1:]
	return r
}
func ErroredBatchEntry(statement, message string) QueryResult {
	r := EmptyResult()
	r.Errored = true
	r.Statement = &statement
	r.Message = &message
	return r
}
func StatementPreview(statement string) string {
	s := strings.Join(strings.Fields(statement), " ")
	r := []rune(s)
	if len(r) > 80 {
		return string(r[:79]) + "…"
	}
	return s
}
func DrainLeftover(next func() (bool, error), allowance int) bool {
	for i := 0; i <= allowance; i++ {
		has, e := next()
		if e != nil {
			return false
		}
		if !has {
			return true
		}
	}
	return false
}

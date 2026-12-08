package mongodb

import (
	"fmt"
	"go.mongodb.org/mongo-driver/v2/bson"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"strings"
	"testing"
	"time"
)

func TestDocumentGridSparseSpillAndTrackedNestedClipping(t *testing.T) {
	docs := []bson.D{{{Key: "title", Value: "first"}, {Key: "_id", Value: int64(1)}, {Key: "nested", Value: bson.D{{Key: "text", Value: strings.Repeat("x", model.MaxCellChars+7)}}}}}
	for i := 0; i < 600; i++ {
		docs = append(docs, bson.D{{Key: "_id", Value: int64(i + 2)}, {Key: fmt.Sprintf("sparse%d", i), Value: int64(i)}})
	}
	result := docsToResult(docs, false, time.Now())
	if len(result.Columns) != 501 || result.Columns[0].Name != "_id" || result.Columns[500].Name != "$other" || !result.CellsTruncated {
		t.Fatal(len(result.Columns), result.CellsTruncated)
	}
	if !strings.Contains(jsonText(t, result.Rows[0][2]), "…[truncated 7 chars]") {
		t.Fatal("nested clipping lost")
	}
	if result.Rows[0][3] != nil || result.Rows[len(result.Rows)-1][500] == nil {
		t.Fatal("sparse null/spill lost")
	}
	ordinary := docsToResult([]bson.D{{{Key: "bio", Value: "ordinary…[truncated 7 chars]"}}}, false, time.Now())
	if ordinary.CellsTruncated {
		t.Fatal("clipping inferred from user string")
	}
}
func TestDocumentGridChargesEscapedJSONAndLateColumns(t *testing.T) {
	docs := make([]bson.D, 0, 501)
	for i := 0; i < 500; i++ {
		docs = append(docs, bson.D{{Key: "_id", Value: int64(i)}, {Key: "text", Value: strings.Repeat("\x01", 16000)}})
	}
	late := bson.D{}
	for i := 0; i < 498; i++ {
		late = append(late, bson.E{Key: fmt.Sprintf("late%d", i), Value: int64(i)})
	}
	docs = append(docs, late)
	result := docsToResult(docs, false, time.Now())
	if len(result.Columns) != 500 || !result.Truncated || result.TruncatedReason == nil || *result.TruncatedReason != model.TruncatedBytes {
		t.Fatal("escaped grid budget missing")
	}
	if uint64(len(jsonText(t, result))) > model.ResultByteBudget {
		t.Fatal("wire budget exceeded")
	}
	if result.Rows[0][499] != nil {
		t.Fatal("late column missing null")
	}
}
func TestSharedSampleViewsAndPipelineCaps(t *testing.T) {
	emptyFirst := newSampleAccumulator()
	emptyFirst.add(nil)
	emptyFirst.add(bson.D{{Key: "later", Value: true}})
	if first := emptyFirst.finish().FirstDoc; len(first) != 0 {
		t.Fatal("empty representative document replaced by later document")
	}
	sample := newSampleAccumulator()
	sample.add(bson.D{{Key: "a", Value: int64(1)}, {Key: "_id", Value: int32(7)}, {Key: "items", Value: bson.A{bson.D{{Key: "nested", Value: bson.D{{Key: "deep", Value: bson.D{{Key: "tooDeep", Value: true}}}}}}}}})
	sample.add(bson.D{{Key: "later", Value: true}, {Key: "a", Value: "different"}})
	out := sample.finish()
	if out.TopLevel[0].Name != "_id" || out.TopLevel[1].Type != "int64" || len(out.TopLevel) != 4 {
		t.Fatal(out.TopLevel)
	}
	hasDeep, hasTooDeep := false, false
	for _, path := range out.Paths {
		hasDeep = hasDeep || path.Name == "items.nested.deep"
		hasTooDeep = hasTooDeep || strings.Contains(path.Name, "tooDeep")
	}
	if !hasDeep || hasTooDeep {
		t.Fatal(out.Paths)
	}
	if structureSampleSize(nil) != 100 {
		t.Fatal("unknown avg")
	}
	avg := int64(370000)
	if structureSampleSize(&avg) != 5 {
		t.Fatal("large docs sample size")
	}
	bounded := boundPipeline([]bson.D{{{Key: "$match", Value: bson.D{}}}}, 50)
	if len(bounded) != 2 || bounded[1][0].Value != int64(51) {
		t.Fatal(bounded)
	}
	write := []bson.D{{{Key: "$out", Value: "target"}}}
	if len(boundPipeline(write, 50)) != 1 {
		t.Fatal("write stage no longer last")
	}
}

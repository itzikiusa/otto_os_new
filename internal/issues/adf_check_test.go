package issues

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func adfRaw(v any) json.RawMessage {
	b, e := json.Marshal(v)
	if e != nil {
		panic(e)
	}
	return b
}
func TestSourceADFAcceptsWellFormedDocument(t *testing.T) {
	ordered := an("orderedList", an("listItem", ap(at("b"))))
	ordered["attrs"] = j{"order": 3}
	d := adoc(ah(2, "H"), ap(at("p")), an("bulletList", an("listItem", ap(at("a")), ordered)), acode("rust", "fn x() {}"), acode("", ""), am("rule"), j{"type": "panel", "attrs": j{"panelType": "warning"}, "content": []any{ap(at("w"))}}, an("blockquote", ap(at("q"))), j{"type": "taskList", "attrs": j{"localId": "l"}, "content": []any{j{"type": "taskItem", "attrs": j{"localId": "t", "state": "DONE"}, "content": []any{at("x")}}}}, an("table", an("tableRow", an("tableHeader", ap(at("h")))), an("tableRow", an("tableCell", ap()))), ap(atm("c", am("code"), al("https://x"))))
	if e := ValidateADF(adfRaw(d)); e != nil {
		t.Fatal(e)
	}
}
func TestSourceADFRejectsEachStructuralViolationWithPath(t *testing.T) {
	tableUnequal := an("table", an("tableRow", an("tableHeader", ap(at("a"))), an("tableHeader", ap(at("b")))), an("tableRow", an("tableCell", ap(at("c")))))
	for _, c := range []struct {
		d      any
		needle string
	}{
		{adoc(ap(at(""))), "content[0].content[0]: empty text"},
		{adoc(at("loose")), `doc cannot contain "text"`},
		{adoc(j{"type": "heading", "attrs": j{"level": 7}}), "heading level"},
		{adoc(j{"type": "bulletList", "content": []any{}}), "at least 1"},
		{adoc(an("bulletList", an("listItem", j{"type": "heading", "attrs": j{"level": 1}}))), "must open with a paragraph"},
		{adoc(an("blockquote", j{"type": "table", "content": []any{}})), `blockquote cannot contain "table"`},
		{adoc(an("codeBlock", atm("x", am("strong")))), "marks are not allowed"},
		{adoc(ap(atm("x", am("code"), am("strong")))), "code mark combines only with link"},
		{adoc(ap(atm("x", am("link")))), "attrs.href"},
		{adoc(j{"type": "panel", "attrs": j{"panelType": "tip"}, "content": []any{ap(at("x"))}}), "panelType"},
		{adoc(tableUnequal), "row has 1 cells, the header row has 2"},
		{adoc(an("table", an("tableRow", j{"type": "tableCell", "content": []any{}}))), "at least 1"},
		{adoc(j{"type": "taskList", "attrs": j{"localId": "l"}, "content": []any{j{"type": "taskItem", "attrs": j{"localId": "t", "state": "MAYBE"}}}}), "TODO or DONE"},
		{adoc(j{"type": "paragraph", "marks": []any{am("strong")}}), "only text nodes carry marks"},
		{adoc(am("mediaSingle")), `doc cannot contain "mediaSingle"`},
		{j{"type": "doc", "version": 2, "content": []any{}}, "version"},
	} {
		if e := ValidateADF(adfRaw(c.d)); e == nil || !strings.Contains(e.Error(), c.needle) {
			t.Fatalf("want%s got%v doc%s", c.needle, e, adfRaw(c.d))
		}
	}
}
func TestSourceADFOutlineIgnoresAddedAttrsAndInlineDetail(t *testing.T) {
	sent := adoc(ah(1, "T"), atable([][]any{{at("a")}, {at("b")}}, [][]any{{at("1")}, {at("2")}}))
	var stored j
	_ = json.Unmarshal(adfRaw(sent), &stored)
	kids := stored["content"].([]any)
	kids[1].(map[string]any)["attrs"] = j{"layout": "center", "localId": "abc"}
	kids[0].(map[string]any)["content"].([]any)[0].(map[string]any)["marks"] = []any{am("strong")}
	if !reflect.DeepEqual(ADFOutline(adfRaw(sent)), ADFOutline(adfRaw(stored))) {
		t.Fatal(ADFOutline(adfRaw(stored)))
	}
	if got := ADFOutline(adfRaw(sent)); len(got) < 2 || got[1] != "table[2x2,header]" {
		t.Fatal(got)
	}
	if got := ADFPlainText(adfRaw(sent)); got != "T a b 1 2" {
		t.Fatal(got)
	}
}
func TestADFTypedIntegersAndSourceErrorInterpolation(t *testing.T) {
	if e := ValidateADF(ADFDocument{"type": "doc", "version": uint64(1), "content": []any{}}); e != nil {
		t.Fatal(e)
	}
	if e := ValidateADF(ADFDocument{"type": "doc", "version": float64(1), "content": []any{}}); e == nil {
		t.Fatal("source f64 version accepted as u64")
	}
	for _, test := range []struct {
		doc  any
		want string
	}{{adoc(am("bad\nkind")), "content[0]: a doc cannot contain \"bad\nkind\""}, {adoc(ap(atm("x", am("bad\nmark")))), "content[0].content[0]: unknown mark \"bad\nmark\""}} {
		if e := ValidateADF(test.doc); e == nil || e.Error() != test.want {
			t.Fatalf("want%q got%v", test.want, e)
		}
	}
	if e := ValidateStorage("<ac:structured-macro ac:name=\"bad\nmacro\" />"); e == nil || e.Error() != "body > ac:structured-macro: unknown macro \"bad\nmacro\"" {
		t.Fatal(e)
	}
}
func TestADFTypedIntegerWidths(t *testing.T) {
	for _, v := range []any{uint(1), uint16(1), int8(1), int16(1), int32(1)} {
		doc := ADFDocument{"type": "doc", "version": v, "content": []any{}}
		if e := ValidateADF(doc); e != nil {
			t.Fatalf("%T: %v", v, e)
		}
	}
	for _, v := range []any{float32(1), float64(1), int8(-1), int16(-1), int32(-1)} {
		doc := ADFDocument{"type": "doc", "version": v, "content": []any{}}
		if e := ValidateADF(doc); e == nil {
			t.Fatalf("source u64 distinguishes %T", v)
		}
	}
}

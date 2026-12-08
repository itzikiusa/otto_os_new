package issues

import (
	"reflect"
	"strings"
	"testing"
)

func TestSourceStorageWellFormednessErrorsNameProblem(t *testing.T) {
	for _, c := range []struct{ bad, needle string }{{"<p>a<br>b</p>", "`</p>` closes `<br>`"}, {"<p>open", "unclosed <p>"}, {"</p>", "closes nothing"}, {"<p>a & b</p>", "bare `&`"}, {"<p>&bogus</p>", "bare `&`"}, {"<a href=x>t</a>", "unquoted value"}, {`<a href="x" href="y">t</a>`, "duplicate attribute"}, {"<p>x<![CDATA[y</p>", "unterminated CDATA"}, {"<p>]]></p>", "stray `]]>`"}, {"<p <b>", "unterminated tag"}, {"<!DOCTYPE html>", "DOCTYPE"}, {"<1p/>", "bad tag name"}, {"</#root>", "closes nothing"}, {"<p>x</p></#root>", "closes nothing"}} {
		if e := CheckWellFormed(c.bad); e == nil || !strings.Contains(e.Error(), c.needle) {
			t.Fatalf("%s want%s got%v", c.bad, c.needle, e)
		}
	}
	for _, ok := range []string{"<p>a &amp; b &#169; &#x1F680; &nbsp;<br /></p><!-- c -->", `<ac:structured-macro ac:name="toc" ac:schema-version="1" />`} {
		if e := CheckWellFormed(ok); e != nil {
			t.Fatal(e)
		}
	}
}
func TestSourceStorageDeepNestingRefused(t *testing.T) {
	deep := strings.Repeat("<b>", 10000) + "x" + strings.Repeat("</b>", 10000)
	if e := CheckWellFormed(deep); e == nil || !strings.Contains(e.Error(), "nests too deeply") {
		t.Fatal(e)
	}
	if got := StorageOutline(deep); !reflect.DeepEqual(got, []string{"unparseable"}) {
		t.Fatal(got)
	}
	if got := StoragePlainText(deep); got != "" {
		t.Fatal(got)
	}
	ok := strings.Repeat("<b>", 256) + "x" + strings.Repeat("</b>", 256)
	if e := CheckWellFormed(ok); e != nil {
		t.Fatal(e)
	}
	over := strings.Repeat("<b>", 257) + "x" + strings.Repeat("</b>", 257)
	if e := CheckWellFormed(over); e == nil {
		t.Fatal("257accepted")
	}
}
func TestSourceStorageElementRules(t *testing.T) {
	for _, c := range []struct{ bad, needle string }{{"<p><ul><li>x</li></ul></p>", "block <ul> inside <p>"}, {"<strong><p>x</p></strong>", "block <p> inside <strong>"}, {"<li>x</li>", "<li> must not be inside <#root>"}, {"<ul><p>x</p></ul>", "<p> is not allowed inside <ul>"}, {"<ul>text</ul>", "text directly inside <ul>"}, {"<table><tr><td>x</td></tr></table>", "<tr> is not allowed inside <table>"}, {"<table><tbody><td>x</td></tbody></table>", "<td> is not allowed inside <tbody>"}, {"<p>a<br>b</br></p>", "must be empty"}, {"<div>x</div>", "<div> is not allowed"}, {"<a>x</a>", "needs href"}, {`<ac:structured-macro ac:name="toc" />`, `unknown macro "toc"`}, {`<ac:structured-macro ac:name="code"></ac:structured-macro>`, "exactly one <ac:plain-text-body>"}, {"<ac:task-list><ac:task><ac:task-status>done</ac:task-status><ac:task-body>x</ac:task-body></ac:task></ac:task-list>", "complete or incomplete"}} {
		if e := ValidateStorage(c.bad); e == nil || !strings.Contains(e.Error(), c.needle) {
			t.Fatal(c, e)
		}
	}
}
func TestSourceStorageOutlineAndTextIgnoreAddedAttrs(t *testing.T) {
	sent := `<h2>T</h2><table><tbody><tr><th><p>a</p></th><th><p>b</p></th></tr><tr><td><p>1</p></td><td><p /></td></tr></tbody></table><ac:structured-macro ac:name="code"><ac:parameter ac:name="language">rust</ac:parameter><ac:plain-text-body><![CDATA[fn x() {}]]></ac:plain-text-body></ac:structured-macro>`
	stored := `<h2>T</h2><table data-layout="default" ac:local-id="q"><colgroup><col style="width: 50%" /><col /></colgroup><tbody><tr><th><p>a</p></th><th><p>b</p></th></tr><tr><td><p>1</p></td><td><p /></td></tr></tbody></table><ac:structured-macro ac:name="code" ac:schema-version="1" ac:macro-id="m1"><ac:parameter ac:name="language">rust</ac:parameter><ac:plain-text-body><![CDATA[fn x() {}]]></ac:plain-text-body></ac:structured-macro>`
	if got := StorageOutline(sent); !reflect.DeepEqual(got, []string{"heading:2", "table[2x2,header]", "code:rust"}) {
		t.Fatal(got)
	}
	if !reflect.DeepEqual(StorageOutline(sent), StorageOutline(stored)) {
		t.Fatal(StorageOutline(stored))
	}
	if got := StoragePlainText(sent); got != "T a b 1 fn x() {}" {
		t.Fatal(got)
	}
	if StoragePlainText(sent) != StoragePlainText(stored) {
		t.Fatal(StoragePlainText(stored))
	}
	if got := StorageOutline("<p>"); !reflect.DeepEqual(got, []string{"unparseable"}) {
		t.Fatal(got)
	}
}

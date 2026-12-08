package gcfg

import (
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
)

type optionEvent struct {
	section, subsection, key, value string
	blank                           bool
}

func optionCallback(events *[]optionEvent) func(string, string, string, string, bool) error {
	return func(s, ss, k, v string, blank bool) error {
		*events = append(*events, optionEvent{s, ss, k, v, blank})
		return nil
	}
}

func TestReadOptionsEmptySubsectionDefaultAndExplicitCompatibility(t *testing.T) {
	input := "[remote \"\"]\nkey=value\n"
	var defaults, zeroOptions, strict []optionEvent
	if err := ReadWithCallback(strings.NewReader(input), optionCallback(&defaults)); err != nil {
		t.Fatal("latest default changed", err)
	}
	if err := ReadWithCallbackOptions(strings.NewReader(input), optionCallback(&zeroOptions), ReadOptions{}); err != nil {
		t.Fatal(err)
	}
	if len(defaults) != 2 || !reflect.DeepEqual(defaults, zeroOptions) {
		t.Fatal(defaults, zeroOptions)
	}
	err := ReadWithCallbackOptions(strings.NewReader(input), optionCallback(&strict), ReadOptions{RejectEmptySubsections: true})
	if err == nil || err.Error() != "1:9: empty subsection name" || len(strict) != 0 {
		t.Fatal("original strict syntax/position/callback boundary changed", err, strict)
	}
}

func TestReadOptionsPreservesValidHeadersValuesAndMultivalueOrder(t *testing.T) {
	input := "# comment\n[section]\nempty=\"\"\nbare\n[remote \" \"]\n"
	// Use valid nonempty whitespace, escaped quote and Unicode subsections;
	// only an actually empty decoded subsection is the compatibility exception.
	input += "url=one\nurl=two\n[remote \"a\\\"b\"]\nkey=value\n[remote \"𐀀\"]\nkey=value\n"
	var defaults, strict []optionEvent
	if err := ReadWithCallback(strings.NewReader(input), optionCallback(&defaults)); err != nil {
		t.Fatal(err)
	}
	if err := ReadWithCallbackOptions(strings.NewReader(input), optionCallback(&strict), ReadOptions{RejectEmptySubsections: true}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(defaults, strict) || len(strict) == 0 {
		t.Fatal(defaults, strict)
	}
}

type optionsFailingReader struct{ err error }

func (r optionsFailingReader) Read([]byte) (int, error) { return 0, r.err }

type optionsSinglePassReader struct {
	t        *testing.T
	text     string
	finished bool
}

func (r *optionsSinglePassReader) Read(p []byte) (int, error) {
	if r.finished {
		r.t.Fatal("compatibility option made a second reader pass")
	}
	n := copy(p, r.text)
	r.text = r.text[n:]
	if len(r.text) == 0 {
		r.finished = true
		return n, io.EOF
	}
	return n, nil
}

func TestReadOptionsPreservesOriginalReaderAndCallbackErrorsWithoutExtraPass(t *testing.T) {
	sentinel := errors.New("original source reader/callback failure")
	calls := 0
	cb := func(string, string, string, string, bool) error { calls++; return sentinel }
	if err := ReadWithCallbackOptions(optionsFailingReader{sentinel}, cb, ReadOptions{RejectEmptySubsections: true}); err != sentinel || calls != 0 {
		t.Fatal(err, calls)
	}
	if err := ReadWithCallbackOptions(&optionsSinglePassReader{t: t, text: "[ok]\nkey=value\n[remote \"\"]\n"}, cb, ReadOptions{RejectEmptySubsections: true}); err != sentinel || calls != 1 {
		t.Fatal("callback error/order normalized or extra reader pass", err, calls)
	}
}

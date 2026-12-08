package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

func TestNoteBodyUsesOnlyAuthorizedDescriptorAndOffset(t *testing.T) {
	name := filepath.Join(t.TempDir(), "note.md")
	const prefix = "---\n# YAML comment\n---\n"
	if err := os.WriteFile(name, []byte(prefix+"# Body\n[[target]] #runtime"), 0600); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	var output bytes.Buffer
	if err := noteBodyFile(file, strconv.Itoa(len(prefix)), &output); err != nil {
		t.Fatal(err)
	}
	var reply noteBodyReply
	if err := json.Unmarshal(output.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	if len(reply.Output.Headings) != 1 || reply.Output.Headings[0].Text != "Body" || len(reply.Output.Links) != 1 {
		t.Fatalf("unexpected metadata: %+v", reply.Output)
	}
}

func TestNoteBodyRejectsBadDescriptorWithoutPartialReply(t *testing.T) {
	name := filepath.Join(t.TempDir(), "bad.md")
	if err := os.WriteFile(name, []byte{0xff}, 0600); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	var output bytes.Buffer
	for _, offset := range []string{"invalid", "-1", "2", "0"} {
		if err := noteBodyFile(file, offset, &output); err == nil || output.Len() != 0 {
			t.Fatalf("accepted invalid UTF-8 or offset %q: %s", offset, output.String())
		}
	}
	if err := os.Truncate(name, maxIndexNoteBytes+1); err != nil {
		t.Fatal(err)
	}
	if err := noteBodyFile(file, "1", &output); err == nil || output.Len() != 0 {
		t.Fatal("accepted an oversized note descriptor")
	}
}

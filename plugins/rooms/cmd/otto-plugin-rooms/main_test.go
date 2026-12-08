package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

func TestWorkerValidatesScreenAndContinuesAfterAnInvalidRequest(t *testing.T) {
	jpeg := []byte{0xff, 0xd8, 0xff, 0xc0, 0, 8, 8, 0, 1, 0, 2, 1}
	valid := `{"version":1,"input":{"kind":"screen","jpeg_base64":"` + base64.StdEncoding.EncodeToString(jpeg) + `"}}`
	requests := `{"version":1,"input":{"kind":"screen","jpeg_base64":"wrong"}}` + "\n" + valid + "\n"
	var output bytes.Buffer
	if err := serve(strings.NewReader(requests), &output); err != nil {
		t.Fatal(err)
	}
	decoder := json.NewDecoder(&output)
	var failed struct {
		Version int
		Error   string
	}
	if err := decoder.Decode(&failed); err != nil || failed.Version != 1 || failed.Error != "Invalid base64 JPEG" {
		t.Fatalf("unexpected invalid-request response %+v, %v", failed, err)
	}
	var passed struct {
		Version int
		Output  struct {
			Width  int
			Height int
		}
	}
	if err := decoder.Decode(&passed); err != nil || passed.Version != 1 || passed.Output.Width != 2 || passed.Output.Height != 1 {
		t.Fatalf("unexpected validation result %+v, %v", passed, err)
	}
}

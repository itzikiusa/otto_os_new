package sqlast

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"testing"
)

type oneByteReader struct{ io.Reader }

func (r oneByteReader) Read(p []byte) (int, error) {
	if len(p) > 1 {
		p = p[:1]
	}
	return r.Reader.Read(p)
}

type shortWriter struct{ bytes.Buffer }

func (w *shortWriter) Write(p []byte) (int, error) {
	if len(p) > 1 {
		p = p[:1]
	}
	return w.Buffer.Write(p)
}

func TestFramesHandleFragmentationAndRejectTruncationBeforeAllocation(t *testing.T) {
	payload := []byte(`{"sql":"SELECT '\\n'"}`)
	var out shortWriter
	if err := WriteFrame(&out, payload, 1024); err != nil {
		t.Fatal(err)
	}
	got, err := ReadFrame(oneByteReader{bytes.NewReader(out.Bytes())}, 1024)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("roundtrip %s %v", got, err)
	}
	for _, truncated := range [][]byte{{}, {0}, {0, 0, 0}, {0, 0, 0, 2, 'a'}} {
		if _, err := ReadFrame(bytes.NewReader(truncated), 1024); err == nil {
			t.Fatalf("accepted truncated frame %x", truncated)
		}
	}
	var header [4]byte
	binary.BigEndian.PutUint32(header[:], ^uint32(0))
	if _, err := ReadFrame(bytes.NewReader(header[:]), 1024); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("oversize header: %v", err)
	}
	if err := WriteFrame(io.Discard, make([]byte, 1025), 1024); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatal(err)
	}
	if _, err := ReadFrame(bytes.NewReader([]byte{0, 0, 0, 0}), 1024); !errors.Is(err, ErrProtocol) {
		t.Fatalf("empty frame: %v", err)
	}
}

func TestRequestControlOptionsAndStrictFields(t *testing.T) {
	raw := []byte(`{"protocol":2,"id":3,"op":"tokenize","dialect":"mysql","options":{"unescape":false,"retain_partial":true}}`)
	request, err := DecodeRequest(raw)
	if err != nil || request.Options == nil || request.Options.Unescape || !request.Options.RetainPartial {
		t.Fatalf("control %+v %v", request, err)
	}
	for _, bad := range []string{`{"protocol":2,"protocol":2,"id":1,"op":"hello"}`, `{"protocol":2,"id":1,"op":"parse","dialect":"sqlite"}`, `{"protocol":2,"id":1,"op":"parse","dialect":"\ud800"}`, `{"protocol":2,"id":1,"op":"parse"}`, `{"protocol":2,"id":1,"op":"hello","unknown":true}`, `{"protocol":2,"id":0,"op":"hello"}`, `{"protocol":99,"id":1,"op":"hello"}`, `{"protocol":2,"id":1,"op":"execute"}`, `{"protocol":2,"id":1,"op":"hello"} {}`, `{"protocol":2,"id":1,"op":"parse","dialect":"mysql","sql":"large data belongs in chunks"}`} {
		if _, err := DecodeRequest([]byte(bad)); err == nil {
			t.Fatalf("invalid control accepted: %s", bad)
		}
	}
}

func TestResponseUnionVersionAndRequestIdentity(t *testing.T) {
	raw := []byte(`{"protocol":2,"id":4,"result":{"parser_version":"0.63.0","number":"18446744073709551615"}}`)
	response, err := DecodeResponse(raw, 4)
	if err != nil || !bytes.Contains(response.Result, []byte("18446744073709551615")) {
		t.Fatalf("response %s %v", response.Result, err)
	}
	failed, err := DecodeResponse([]byte(`{"protocol":2,"id":4,"error":{"kind":"syntax","message":"sql parser error: Expected: an expression"}}`), 4)
	if err != nil || failed.Error == nil || failed.Error.Kind != "syntax" {
		t.Fatalf("syntax response %+v %v", failed, err)
	}
	for _, bad := range []string{
		`{"protocol":2,"id":5,"result":{}}`,
		`{"protocol":2,"id":4,"result":{},"error":{"kind":"panic","message":""}}`,
		`{"protocol":2,"id":4,"result":null}`,
		`{"protocol":2,"id":4}`,
		`{"protocol":2,"id":4,"error":{"kind":"allow","message":"yes"}}`,
	} {
		if _, err := DecodeResponse([]byte(bad), 4); err == nil {
			t.Fatalf("invalid response accepted: %s", bad)
		}
	}
}

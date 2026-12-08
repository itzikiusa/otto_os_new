package main

import (
	jsonv2 "encoding/json/v2"
	"errors"
	"io"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/itzikiusa/otto-plugin-vault/internal/notebody"
	"github.com/itzikiusa/otto-plugin-vault/internal/workertelemetry"
)

const maxIndexNoteBytes = 4 * 1024 * 1024

type noteBodyReply struct {
	Version          int                          `json:"version"`
	Output           notebody.Metadata            `json:"output"`
	AssemblyNS       int64                        `json:"assembly_ns"`
	SampledTelemetry bool                         `json:"sampled_telemetry,omitempty"`
	NoteRead         bool                         `json:"note_read,omitempty"`
	SHA256           string                       `json:"sha256,omitempty"`
	Telemetry        *workertelemetry.Measurement `json:"telemetry,omitempty"`
}

// The host passes its already-authorized file descriptor as stdin and the
// byte offset after its existing frontmatter split. No path lookup is needed.
func noteBodyFile(file *os.File, offsetArg string, output io.Writer) error {
	offset, err := strconv.ParseInt(offsetArg, 10, 64)
	if err != nil || offset < 0 {
		return errors.New("invalid note body offset")
	}
	meta, err := file.Stat()
	if err != nil || !meta.Mode().IsRegular() || meta.Size() > maxIndexNoteBytes || offset > meta.Size() {
		return errors.New("invalid or oversized note descriptor")
	}
	var body strings.Builder
	length := meta.Size() - offset
	body.Grow(int(length))
	if _, err := io.CopyN(&body, io.NewSectionReader(file, offset, length), length); err != nil {
		return errors.New("note descriptor changed during read")
	}
	encoded, err := encodeNoteBody(body.String())
	if err != nil {
		return err
	}
	return writeNoteFramePart(output, append(encoded, '\n'))
}

func encodeNoteBody(text string) ([]byte, error) {
	return encodeNoteBodyProjection(text, workertelemetry.Invocation{}, false, "")
}

func encodeNoteBodyProjection(text string, invocation workertelemetry.Invocation, handshake bool, sha256 string) ([]byte, error) {
	if !utf8.ValidString(text) {
		return nil, errors.New("note body requires host lossy-UTF-8 decoding")
	}
	start := time.Now()
	metadata := notebody.Scan(text)
	reply := noteBodyReply{
		Version: protocolVersion, Output: metadata, AssemblyNS: time.Since(start).Nanoseconds(),
		SampledTelemetry: handshake, NoteRead: handshake, SHA256: sha256, Telemetry: invocation.Finish(true),
	}
	encoded, err := jsonv2.Marshal(reply)
	if err != nil || len(encoded)+1 >= maxFrame {
		return nil, errors.New("invalid or oversized note metadata")
	}
	return encoded, nil
}

func writeNoteFramePart(output io.Writer, part []byte) error {
	n, err := output.Write(part)
	if err == nil && n != len(part) {
		return io.ErrShortWrite
	}
	return err
}

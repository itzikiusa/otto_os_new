// Command otto-plugin-rooms serves the private Otto worker protocol.
package main

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"os"

	"github.com/itzikiusa/otto-plugin-rooms/internal/journal"
	"github.com/itzikiusa/otto-plugin-rooms/internal/recapmedia"
	"github.com/itzikiusa/otto-plugin-rooms/internal/speech"
	"github.com/itzikiusa/otto-plugin-rooms/internal/workertelemetry"
)

const (
	protocolVersion = 1
	maxFrame        = 2 * 1024 * 1024
)

type roomInput struct {
	Kind       string         `json:"kind"`
	WAV        string         `json:"wav_base64"`
	JPEG       string         `json:"jpeg_base64"`
	Transcript string         `json:"transcript_base64"`
	DurationMS uint64         `json:"duration_ms"`
	Journal    *journal.Input `json:"journal"`
}

type request struct {
	Version   int             `json:"version"`
	Input     roomInput       `json:"input"`
	Telemetry json.RawMessage `json:"telemetry"`
}

type response struct {
	Version   int                          `json:"version"`
	Output    any                          `json:"output,omitempty"`
	Error     string                       `json:"error,omitempty"`
	Telemetry *workertelemetry.Measurement `json:"telemetry,omitempty"`
}

func process(frame []byte) response {
	result := response{Version: protocolVersion}
	var req request
	if err := json.Unmarshal(frame, &req); err != nil || req.Version != protocolVersion {
		result.Error = "invalid worker request"
		return result
	}
	invocation := workertelemetry.Start(req.Telemetry)

	var err error
	switch req.Input.Kind {
	case "audio":
		var duration uint64
		duration, err = recapmedia.Audio(req.Input.WAV, req.Input.DurationMS)
		result.Output = struct {
			DurationMS uint64         `json:"duration_ms"`
			Journal    *journal.Input `json:"journal"`
		}{DurationMS: duration}
	case "screen":
		result.Output, err = recapmedia.Screen(req.Input.JPEG)
	case "archive_index":
		if req.Input.Journal == nil {
			result.Error = "invalid recap journal"
			break
		}
		result.Output, err = journal.Scan(*req.Input.Journal)
		if err != nil {
			err = errors.New("recap journal requires native scan")
		}
	case "speech_segments":
		var transcript []byte
		transcript, err = base64.StdEncoding.Strict().DecodeString(req.Input.Transcript)
		if err == nil {
			result.Output, err = speech.Segments(transcript, req.Input.DurationMS)
		}
	default:
		result.Error = "unknown Room media kind"
	}
	if err != nil {
		result.Output = nil
		result.Error = err.Error()
	}
	result.Telemetry = invocation.Finish(result.Error == "")
	return result
}

func serve(input io.Reader, output io.Writer) error {
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 4096), maxFrame)
	for scanner.Scan() {
		reply, err := json.Marshal(process(scanner.Bytes()))
		if err != nil {
			return err
		}
		if _, err := output.Write(append(reply, '\n')); err != nil {
			return err
		}
	}
	return scanner.Err()
}

func main() {
	serveMode := serve
	if len(os.Args) == 2 && os.Args[1] == "--room-terminal-search" {
		serveMode = serveTerminalSearch
	}
	if err := serveMode(os.Stdin, os.Stdout); err != nil {
		os.Exit(1)
	}
}

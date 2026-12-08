// Command otto-plugin-agents serves the archived conversation pager.
package main

import (
	"bufio"
	"crypto/sha256"
	"encoding/json"
	"io"
	"math/bits"
	"os"
	"slices"
	"strconv"

	"github.com/itzikiusa/otto-plugin-agents/internal/workertelemetry"
)

const (
	protocolVersion = 1
	maxFrame        = 16 * 1024 * 1024
	maxPageTurns    = 500
)

type archivePage struct {
	Base       uint64      `json:"base"`
	Before     *uint64     `json:"before"`
	Limit      int         `json:"limit"`
	ByteBudget uint64      `json:"byte_budget"`
	LineBudget uint64      `json:"line_budget"`
	Turns      [][3]uint64 `json:"turns"` // first record position, estimated bytes, and estimated lines
}

type pagePlan struct {
	Indices    []int  `json:"indices"`
	Cursor     string `json:"cursor"`
	HasEarlier bool   `json:"has_earlier"`
}

type request struct {
	Version   int             `json:"version"`
	Input     *archivePage    `json:"input"`
	Telemetry json.RawMessage `json:"telemetry"`
}

type response struct {
	Version   int                          `json:"version"`
	Output    *pagePlan                    `json:"output,omitempty"`
	Error     string                       `json:"error,omitempty"`
	Telemetry *workertelemetry.Measurement `json:"telemetry,omitempty"`
}

func plusSaturating(left, right uint64) uint64 {
	added, carry := bits.Add64(left, right, 0)
	if carry != 0 {
		return ^uint64(0)
	}
	return added
}

func (page archivePage) plan() *pagePlan {
	limit := min(max(page.Limit, 1), maxPageTurns)
	result := &pagePlan{Indices: make([]int, 0, min(limit, len(page.Turns))), HasEarlier: page.Base > 0}
	var bytes, lines uint64
	for index := len(page.Turns) - 1; index >= 0; index-- {
		turn := page.Turns[index]
		if turn[0] < page.Base || page.Before != nil && turn[0] >= *page.Before {
			continue
		}
		bytes = plusSaturating(bytes, turn[1])
		lines = plusSaturating(lines, turn[2])
		if len(result.Indices) >= limit || len(result.Indices) > 0 && (bytes > page.ByteBudget || lines > page.LineBudget) {
			result.HasEarlier = true
			break
		}
		result.Indices = append(result.Indices, index)
	}
	slices.Reverse(result.Indices)
	cursor := page.Base
	if len(result.Indices) > 0 {
		cursor = page.Turns[result.Indices[0]][0]
	} else if cursor == 0 && page.Before != nil {
		cursor = *page.Before
	}
	result.Cursor = strconv.FormatUint(cursor, 10)
	return result
}

func process(frame []byte) response {
	var req request
	reply := response{Version: protocolVersion}
	if err := json.Unmarshal(frame, &req); err != nil || req.Version != protocolVersion || req.Input == nil {
		reply.Error = "invalid archived conversation request"
		return reply
	}
	invocation := workertelemetry.Start(req.Telemetry)
	reply.Output = req.Input.plan()
	reply.Telemetry = invocation.Finish(true)
	return reply
}

type cachedPage struct {
	key  [sha256.Size]byte
	plan *pagePlan
}

// Large pages repeat while an unchanged archive is open. Cache only Go's
// small selection under the digest of the exact numeric input envelope.
type pageCache struct {
	entries [4]cachedPage
	next    int
}

func (cache *pageCache) process(frame []byte) response {
	if len(frame) < 4096 {
		return process(frame)
	}
	key := sha256.Sum256(frame)
	for _, entry := range cache.entries {
		if entry.plan != nil && key == entry.key {
			return response{Version: protocolVersion, Output: entry.plan}
		}
	}
	result := process(frame)
	if result.Output != nil && result.Telemetry == nil {
		cache.entries[cache.next] = cachedPage{key: key, plan: result.Output}
		cache.next = (cache.next + 1) % len(cache.entries)
	}
	return result
}

func serve(input io.Reader, output io.Writer) error {
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 4096), maxFrame)
	var cache pageCache
	for scanner.Scan() {
		frame, err := json.Marshal(cache.process(scanner.Bytes()))
		if err != nil || len(frame) >= maxFrame-1 {
			frame = []byte(`{"version":1,"error":"invalid or oversized archived conversation reply"}`)
		}
		if _, err := output.Write(append(frame, '\n')); err != nil {
			return err
		}
	}
	return scanner.Err()
}

func main() {
	if len(os.Args) != 1 || serve(os.Stdin, os.Stdout) != nil {
		os.Exit(1)
	}
}

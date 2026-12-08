// Command otto-plugin-usage computes estimates and comparisons over Otto's private pipe.
package main

import (
	"bufio"
	"encoding/json"
	"io"
	"os"

	"github.com/itzikiusa/otto-plugin-usage/internal/accounting"
	"github.com/itzikiusa/otto-plugin-usage/internal/pricing"
	"github.com/itzikiusa/otto-plugin-usage/internal/workertelemetry"
)

const (
	protocolVersion = 1
	maxFrame        = 16 * 1024 * 1024
)

type request struct {
	Version   int             `json:"version"`
	Input     *input          `json:"input"`
	Telemetry json.RawMessage `json:"telemetry"`
}

type input struct {
	Operation      string                   `json:"operation"`
	Model          string                   `json:"model"`
	InputTokens    uint64                   `json:"input_tokens"`
	OutputTokens   uint64                   `json:"output_tokens"`
	CacheRead      uint64                   `json:"cache_read_tokens"`
	CacheWrite     uint64                   `json:"cache_write_tokens"`
	CacheWriteHour uint64                   `json:"cache_write_1h_tokens"`
	Ours           []accounting.OurCell     `json:"ours"`
	Theirs         []accounting.TheirCell   `json:"theirs"`
	Grouped        []accounting.ReportGroup `json:"grouped"`
	DailyModels    bool                     `json:"daily_models"`
}

type estimate struct {
	CostUSD    float64 `json:"cost_usd"`
	PricedAsOf string  `json:"priced_as_of"`
}

type response struct {
	Version   int                          `json:"version"`
	Output    any                          `json:"output,omitempty"`
	Error     string                       `json:"error,omitempty"`
	Telemetry *workertelemetry.Measurement `json:"telemetry,omitempty"`
}

func process(frame []byte) response {
	var req request
	out := response{Version: protocolVersion}
	if err := json.Unmarshal(frame, &req); err != nil || req.Version != protocolVersion || req.Input == nil {
		out.Error = "invalid usage request"
		return out
	}
	in := req.Input
	invocation := workertelemetry.Start(req.Telemetry)
	switch in.Operation {
	case "estimate":
		out.Output = estimate{
			CostUSD: pricing.EstimateCostWith1h(in.Model, in.InputTokens, in.OutputTokens,
				in.CacheRead, in.CacheWrite, in.CacheWriteHour),
			PricedAsOf: pricing.PricedAsOf,
		}
	case "compare":
		out.Output = accounting.Compare(in.Ours, in.Theirs)
	case "report":
		out.Output = accounting.RollupReport(in.Grouped, in.DailyModels)
	default:
		out.Error = "unsupported usage operation"
	}
	out.Telemetry = invocation.Finish(out.Error == "")
	return out
}

func serve(input io.Reader, output io.Writer) error {
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 4096), maxFrame)
	for scanner.Scan() {
		reply, err := json.Marshal(process(scanner.Bytes()))
		if err != nil || len(reply) >= maxFrame {
			reply = []byte(`{"version":1,"error":"invalid or oversized usage response"}`)
		}
		if _, err := output.Write(append(reply, '\n')); err != nil {
			return err
		}
	}
	return scanner.Err()
}

func main() {
	if err := serve(os.Stdin, os.Stdout); err != nil {
		os.Exit(1)
	}
}

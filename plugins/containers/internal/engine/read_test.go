package engine

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

const listFixture = `[
  {"Id":"exited","Names":null,"State":"exited","Created":999},
  {"Id":"sha256:0123456789abcdef","Names":[" /app "],"Image":" fixture:one ","ImageID":"sha256:app",
   "Command":" run ","State":" RUNNING ","Status":"Up 2 seconds (healthy)","Created":22,
   "Labels":{"com.docker.compose.project":"fixture","com.docker.compose.service":"app",
     "com.docker.compose.project.working_dir":"/fixture"},
   "Ports":[{"IP":"127.0.0.1","PrivatePort":80,"PublicPort":8080,"Type":"tcp"},
     {"IP":"::","PrivatePort":80,"PublicPort":8080,"Type":"tcp"},
     {"PrivatePort":81,"PublicPort":8081,"Type":"udp"},{"PrivatePort":90}],
   "NetworkSettings":{"Networks":{"z":{},"a":{}}},"Mounts":[{}]},
  {"Id":"sidecar","Names":["/sidecar"],"State":"running","Status":"(health: starting)","Created":21,
   "Labels":{"com.docker.compose.project":"fixture"}}
]`

const networksFixture = `[
  {"Id":"sha256:0123456789abcdef","Name":"fixture","Driver":"bridge","Scope":"local",
   "IPAM":{"Config":[{"Subnet":"192.0.2.0/24","Gateway":"192.0.2.1"}]},
   "Containers":{"abc":{"Name":"web","IPv4Address":"192.0.2.10/24"}},
   "Labels":{"app":"fixture","ignored_by_host":42}},
  {"Name":"podman","Driver":"bridge","Containers":null},
  {"Name":"bridge","Labels":null}
]`

const statsFixture = `{
  "read":" 2026-12-05T00:00:00Z ","cpu_stats":{"system_cpu_usage":1600,"online_cpus":2,"cpu_usage":{"total_usage":220}},
  "precpu_stats":{"system_cpu_usage":1500,"cpu_usage":{"total_usage":200}},
  "memory_stats":{"usage":900,"limit":2000,"stats":{"inactive_file":100,"cache":200}},
  "networks":{"eth0":{"rx_bytes":18446744073709551610,"tx_bytes":7},"eth1":{"rx_bytes":20,"tx_bytes":12}},
  "blkio_stats":{"io_service_bytes_recursive":[{"op":"Read","value":9},{"op":" WRITE ","value":11}]},
  "pids_stats":{"current":3}
}`

func startFixture(t testing.TB) (string, *atomic.Int32) {
	t.Helper()
	dir, err := os.MkdirTemp("", "otto-ctr-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "engine.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	var requests atomic.Int32
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != http.MethodGet || r.Host != "localhost" || r.Header.Get("X-Otto-Background") != "1" ||
			r.Header.Get("X-Kiri-Background") != "1" {
			http.Error(w, "mismatched Docker fixture request", http.StatusBadRequest)
			return
		}
		switch r.RequestURI {
		case "/v1.47/containers/json?all=true", "/v1.47/containers/json?all=false":
			fmt.Fprint(w, listFixture)
		case "/v1.47/containers/app%3Aedge/stats?stream=false":
			fmt.Fprint(w, statsFixture)
		case "/v1.47/networks":
			fmt.Fprint(w, networksFixture)
		case "/v1.47/containers/app%3Aedge/logs?stdout=true&stderr=true&tail=200&timestamps=true",
			"/v1.47/containers/app%3Aedge/logs?stdout=true&stderr=true&tail=3&timestamps=true&since=42":
			w.Write(logFrame(1, "2026-12-05T00:00:01.001Z first\n"))
			w.Write(logFrame(2, "2026-12-05T01:00:02+01:00 second\n"))
		default:
			http.NotFound(w, r)
		}
	})}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = server.Serve(listener)
	}()
	t.Cleanup(func() {
		_ = server.Close()
		<-done
	})
	return socket, &requests
}

func payload(t testing.TB, req request) []byte {
	t.Helper()
	data, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestUnixSocketReadDTOs(t *testing.T) {
	socket, requests := startFixture(t)
	var reader Reader
	value, err := reader.Handle(t.Context(), payload(t, request{Operation: "list", Socket: socket, All: true}))
	if err != nil {
		t.Fatal(err)
	}
	list := value.(listResponse)
	if len(list.Containers) != 3 || len(list.Stacks) != 1 || list.Truncated {
		t.Fatalf("list = %+v", list)
	}
	app := list.Containers[0]
	if app.Name != "app" || app.ShortID != "0123456789ab" || app.Health != "healthy" || app.Command != "run" ||
		app.MountsCount != 1 || !reflect.DeepEqual(app.Networks, []string{"a", "z"}) || len(app.Ports) != 3 ||
		app.Ports[0].URL != "http://localhost:8080" || app.Ports[0].IP != "127.0.0.1" || app.Ports[1].URL != "" ||
		app.Ports[2].Protocol != "tcp" || list.Containers[2].Name != "exited" || list.Containers[2].Labels == nil {
		t.Fatalf("containers = %+v", list.Containers)
	}
	stack := list.Stacks[0]
	if stack.Project != "fixture" || stack.Running != 2 || stack.Total != 2 || *stack.WorkingDir != "/fixture" ||
		!reflect.DeepEqual(stack.ContainerIDs, []string{"sha256:0123456789abcdef", "sidecar"}) {
		t.Fatalf("stack = %+v", stack)
	}
	value, err = reader.Handle(t.Context(), payload(t, request{Operation: "stats", Socket: socket, ID: "app:edge"}))
	if err != nil {
		t.Fatal(err)
	}
	want := statsResponse{
		ContainerID: "app:edge", ReadAt: "2026-12-05T00:00:00Z", CPUPercent: 40,
		MemoryUsageBytes: 800, MemoryLimitBytes: 2000, MemoryPercent: 40,
		NetRXBytes: ^uint64(0), NetTXBytes: 19, BlockReadBytes: 9, BlockWriteBytes: 11, PIDs: 3,
	}
	if value != want || requests.Load() != 2 {
		t.Fatalf("stats = %+v, HTTP calls = %d", value, requests.Load())
	}
}

func TestUnixSocketNetworkInventoryPreservesEngineRows(t *testing.T) {
	socket, requests := startFixture(t)
	var reader Reader
	value, err := reader.Handle(t.Context(), payload(t, request{Operation: "networks", Socket: socket}))
	if err != nil {
		t.Fatal(err)
	}
	raw, ok := value.(json.RawMessage)
	if !ok || !bytes.Equal(raw, []byte(networksFixture)) || requests.Load() != 1 {
		t.Fatalf("network response = %s, HTTP calls = %d", raw, requests.Load())
	}
}

func TestUnsupportedRequestsDoNotReachDocker(t *testing.T) {
	socket, requests := startFixture(t)
	var reader Reader
	for _, req := range []request{
		{Operation: "prune", Socket: socket},
		{Operation: "stats", Socket: socket, ID: "../info"},
		{Operation: "list", Socket: "relative.sock"},
	} {
		if output, err := reader.Handle(t.Context(), payload(t, req)); err == nil || output != nil {
			t.Fatalf("request %+v was accepted: %v, %v", req, output, err)
		}
	}
	if requests.Load() != 0 {
		t.Fatalf("unexpected HTTP calls = %d", requests.Load())
	}
}

func logFrame(kind byte, text string) []byte {
	var header [8]byte
	header[0] = kind
	binary.BigEndian.PutUint32(header[4:], uint32(len(text)))
	return append(header[:], text...)
}

func TestUnixDockerLogsPreserveCursor(t *testing.T) {
	socket, requests := startFixture(t)
	var reader Reader
	tail, since := uint32(2), int64(42)
	value, err := reader.Handle(t.Context(), payload(t, request{
		Operation: "logs", Socket: socket, ID: "app:edge", Timestamps: true, Tail: &tail, Since: &since,
	}))
	if err != nil {
		t.Fatal(err)
	}
	output := value.(logsResponse)
	want := []logLine{{Stream: "stdout", Timestamp: "2026-12-05T00:00:01.001Z", Text: "first"},
		{Stream: "stderr", Timestamp: "2026-12-05T01:00:02+01:00", Text: "second"}}
	if !reflect.DeepEqual(output.Lines, want) || output.Truncated || output.BoundaryUnknown ||
		output.NextSince == nil || *output.NextSince != 1796428802 || requests.Load() != 1 {
		t.Fatalf("logs = %+v, HTTP calls = %d", output, requests.Load())
	}
}

func TestDockerLogsKeepBoundedSuffixAndDoNotAdvanceOnCut(t *testing.T) {
	tail := uint32(2)
	req := request{ID: "fixture", Tail: &tail, Timestamps: true}
	data := "2026-12-05T00:00:01Z first\n2026-12-05T00:00:02Z second\n2026-12-05T00:00:03Z last"
	full, err := readLogs(req, strings.NewReader(data), int64(len(data)))
	if err != nil || !full.Truncated || full.BoundaryUnknown || len(full.Lines) != 2 ||
		full.Lines[0].Text != "second" || full.Lines[1].Text != "last" || full.NextSince == nil ||
		*full.NextSince != 1796428803 {
		t.Fatalf("full = %+v, error = %v", full, err)
	}
	cut, err := readLogs(req, strings.NewReader(data), int64(len(data)-1))
	if err != nil || !cut.Truncated || !cut.BoundaryUnknown || len(cut.Lines) != 2 ||
		cut.Lines[1].Text != "second" || cut.NextSince != nil {
		t.Fatalf("cut = %+v, error = %v", cut, err)
	}
}

func TestDockerLogsJoinFramesPerStreamAndClampLongLines(t *testing.T) {
	var frames bytes.Buffer
	frames.Write(logFrame(1, "open-"))
	frames.Write(logFrame(2, "warning\r\n"))
	frames.Write(logFrame(1, "close\n"))
	frames.Write(logFrame(1, strings.Repeat("x", maxLineBytes+3)+"\n"))
	decoded, err := readLogs(request{ID: "fixture"}, &frames, maxLogScan)
	if err != nil || !decoded.Truncated || decoded.BoundaryUnknown || len(decoded.Lines) != 3 ||
		decoded.Lines[0] != (logLine{Stream: "stderr", Text: "warning"}) ||
		decoded.Lines[1] != (logLine{Stream: "stdout", Text: "open-close"}) ||
		decoded.Lines[2].Text != strings.Repeat("x", maxLineBytes)+"… [truncated]" {
		t.Fatalf("logs were not joined and clamped: error=%v lines=%d truncated=%t", err, len(decoded.Lines), decoded.Truncated)
	}
}

func BenchmarkUnixDockerReads(b *testing.B) {
	socket, _ := startFixture(b)
	for _, op := range []string{"list", "stats", "logs"} {
		b.Run(op, func(b *testing.B) {
			var reader Reader
			input := payload(b, request{Operation: op, Socket: socket, All: true, ID: "app:edge", Timestamps: true})
			if _, err := reader.Handle(context.Background(), input); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				value, err := reader.Handle(context.Background(), input)
				if err != nil {
					b.Fatal(err)
				}
				if _, err := json.Marshal(value); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

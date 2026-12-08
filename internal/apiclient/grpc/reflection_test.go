package grpcclient

import (
	"context"
	"errors"
	"fmt"
	g "google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	rp "google.golang.org/grpc/reflection/grpc_reflection_v1alpha"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
	"io"
	"net"
	"otto/internal/core"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type reflectionFixture struct {
	rp.UnimplementedServerReflectionServer
	files           [][]byte
	calls           atomic.Int32
	mode            string
	entered         chan *rp.ServerReflectionRequest
	ended           chan error
	hasWireDeadline atomic.Bool
}

func (f *reflectionFixture) ServerReflectionInfo(s rp.ServerReflection_ServerReflectionInfoServer) error {
	f.calls.Add(1)
	if f.mode == "stall" {
		request, err := s.Recv()
		if err != nil {
			return err
		}
		_, hasDeadline := s.Context().Deadline()
		f.hasWireDeadline.Store(hasDeadline)
		f.entered <- request
		defer close(f.ended)
		<-s.Context().Done()
		f.ended <- s.Context().Err()
		return s.Context().Err()
	}
	for {
		r, e := s.Recv()
		if e == io.EOF {
			return nil
		}
		if e != nil {
			return e
		}
		if r.GetListServices() != "" {
			names := []*rp.ServiceResponse{{Name: "grpc.reflection.v1alpha.ServerReflection"}, {Name: "demo.Greeter"}, {Name: "demo.Greeter"}}
			if f.mode == "services" {
				names = nil
				for i := 0; i < 1025; i++ {
					names = append(names, &rp.ServiceResponse{Name: fmt.Sprint("service", i)})
				}
			}
			msg := &rp.ServerReflectionResponse{MessageResponse: &rp.ServerReflectionResponse_ListServicesResponse{ListServicesResponse: &rp.ListServiceResponse{Service: names}}}
			if f.mode == "bytes" {
				msg.GetListServicesResponse().Service = []*rp.ServiceResponse{{Name: "grpc.reflection" + strings.Repeat("x", 1024*1024)}}
			}
			if f.mode == "messages" || f.mode == "bytes" {
				repeats := 2049
				if f.mode == "bytes" {
					repeats = 9
				}
				for i := 0; i < repeats; i++ {
					if e = s.Send(msg); e != nil {
						return e
					}
				}
			} else if e = s.Send(msg); e != nil {
				return e
			}
			if f.mode == "listing-error" {
				return status.Error(codes.Internal, "listing failed")
			}
		} else {
			if f.mode == "fetch-error" {
				return status.Error(codes.Internal, "fetch failed")
			}
			files := f.files
			if f.mode == "files" {
				files = nil
				for i := 0; i < 4097; i++ {
					name := fmt.Sprint("file", i, ".proto")
					data, _ := proto.Marshal(&descriptorpb.FileDescriptorProto{Name: &name})
					files = append(files, data)
				}
			}
			if e = s.Send(&rp.ServerReflectionResponse{MessageResponse: &rp.ServerReflectionResponse_FileDescriptorResponse{FileDescriptorResponse: &rp.FileDescriptorResponse{FileDescriptorProto: files}}}); e != nil {
				return e
			}
		}
	}
}
func startReflectionFixture(t *testing.T, e *Engine, mode string) (string, *reflectionFixture) {
	t.Helper()
	pool, err := e.compile(context.Background(), sampleProto)
	if err != nil {
		t.Fatal(err)
	}
	f := &reflectionFixture{mode: mode, entered: make(chan *rp.ServerReflectionRequest, 1), ended: make(chan error, 1)}
	pool.files.RangeFiles(func(d protoreflect.FileDescriptor) bool {
		b, err := proto.Marshal(protodesc.ToFileDescriptorProto(d))
		if err != nil {
			t.Fatal(err)
		}
		f.files = append(f.files, b)
		return true
	})
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := g.NewServer()
	rp.RegisterServerReflectionServer(s, f)
	serveDone := make(chan struct{})
	go func() { defer close(serveDone); _ = s.Serve(listener) }()
	t.Cleanup(func() { s.Stop(); <-serveDone })
	return "http://" + listener.Addr().String(), f
}
func TestRealReflectionTwoRPCsCacheAndFresh(t *testing.T) {
	t.Parallel()
	e, _ := New(Options{})
	defer e.Close()
	url, f := startReflectionFixture(t, e, "")
	p, err := e.reflected(context.Background(), url, nil, true, false)
	if err != nil || findMethod(p, "/demo.Greeter/SayHello") == nil {
		t.Fatal(p, err)
	}
	if f.calls.Load() != 2 {
		t.Fatal("missing descriptor RPC", f.calls.Load())
	}
	_, err = e.reflected(context.Background(), url, nil, true, false)
	if err != nil || f.calls.Load() != 2 {
		t.Fatal("cached reflection redialed", err)
	}
	out, err := e.Reflect(context.Background(), ReflectRequest{URL: url}, Policy{AllowLocal: true})
	if err != nil || len(out.Services) != 1 || f.calls.Load() != 4 {
		t.Fatal(out, err, f.calls.Load())
	}
}
func TestReflectionSourceLimitsAndNoPartialSchema(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"services", "messages", "bytes", "listing-error", "fetch-error", "files", "stall"} {
		t.Run(mode, func(t *testing.T) {
			e, _ := New(Options{})
			defer e.Close()
			e.reflectTimeout = 5 * time.Second
			if mode == "stall" {
				e.reflectTimeout = 80 * time.Millisecond
			}
			url, _ := startReflectionFixture(t, e, mode)
			_, err := e.Reflect(context.Background(), ReflectRequest{URL: url}, Policy{AllowLocal: true})
			if err == nil {
				t.Fatal("partial schema accepted")
			}
			want := map[string]string{"services": "service limit", "messages": "response limit", "bytes": "response limit", "listing-error": "listing failed", "fetch-error": "descriptors failed", "files": "file limit", "stall": "reflection timed out"}[mode]
			if !strings.Contains(err.Error(), want) {
				t.Fatal(err)
			}
		})
	}
}

// Exact source deadline on real HTTP/2: the owned clock controls only when
// its context expires, never the production duration, peer or returned outcome.
func TestOriginalReflectionDeadlineTwentySeconds(t *testing.T) {
	t.Parallel()
	e, _ := New(Options{})
	defer e.Close()
	if e.reflectTimeout != 20*time.Second || e.callTimeout != 60*time.Second {
		t.Fatal("source default budgets changed")
	}
	clock := newReflectionDeadlineClock()
	e.reflectionDeadline = clock.withTimeout
	url, peer := startReflectionFixture(t, e, "stall")
	ctx, cancel := context.WithTimeout(context.Background(), 22*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() { _, err := e.Reflect(ctx, ReflectRequest{URL: url}, Policy{AllowLocal: true}); result <- err }()
	record := awaitReflectionDeadline(t, clock.registered)
	if record.duration != 20*time.Second {
		t.Fatal("reflection registered a shortened deadline", record.duration)
	}
	request := awaitReflectionDeadline(t, peer.entered)
	if request.GetListServices() != "*" || peer.calls.Load() != 1 || peer.hasWireDeadline.Load() {
		t.Fatal("actual reflection ListServices stream was not received", request)
	}
	// The child exercises the same context cancellation propagation used by
	// metadata.NewOutgoingContext and rpcConn.NewStream's context.WithCancel.
	child, childCancel := context.WithCancel(record)
	defer childCancel()
	clock.advance(20*time.Second - time.Millisecond)
	if record.Err() != nil || child.Err() != nil || ctx.Err() != nil {
		t.Fatal("deadline fired before the exact source budget")
	}
	select {
	case err := <-result:
		t.Fatal("reflection completed before its source deadline", err)
	default:
	}
	clock.advance(time.Millisecond)
	<-record.Done()
	awaitReflectionDeadline(t, child.Done())
	if record.Err() != context.DeadlineExceeded || context.Cause(record) != context.DeadlineExceeded || child.Err() != context.DeadlineExceeded || context.Cause(child) != context.DeadlineExceeded {
		t.Fatal("deadline context/derived child did not retain DeadlineExceeded")
	}
	err := awaitReflectionDeadline(t, result)
	if err == nil || !strings.Contains(err.Error(), "reflection timed out") {
		t.Fatal("reflection did not enforce its own source deadline", err)
	}
	var typed core.Error
	if !errors.As(err, &typed) || typed.Kind != core.Upstream || typed.Detail != "reflection timed out after 20s" {
		t.Fatal("original typed reflection deadline mapping changed", err)
	}
	if ctx.Err() != nil {
		t.Fatal("caller deadline, rather than reflection deadline, ended the call")
	}
	if err := awaitReflectionDeadline(t, peer.ended); err != context.Canceled {
		t.Fatal("local deadline did not cancel the actual unadvertised-deadline wire stream", err)
	}
	// The peer's deferred close proves its handler unwound; Serve is separately
	// stopped and joined by the fixture's original owner in Cleanup.
	awaitReflectionDeadline(t, peer.ended)
	closed := make(chan error, 1)
	go func() { closed <- e.Close() }()
	if err := awaitReflectionDeadline(t, closed); err != nil {
		t.Fatal("engine did not join the completed reflection operation", err)
	}
}

func TestOwnedReflectionDeadlinePreservesCallerCancellationAndEngineClose(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"caller", "engine"} {
		t.Run(kind, func(t *testing.T) {
			e, _ := New(Options{})
			defer e.Close()
			clock := newReflectionDeadlineClock()
			e.reflectionDeadline = clock.withTimeout
			url, peer := startReflectionFixture(t, e, "stall")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			result := make(chan error, 1)
			go func() { _, err := e.Reflect(ctx, ReflectRequest{URL: url}, Policy{AllowLocal: true}); result <- err }()
			record := awaitReflectionDeadline(t, clock.registered)
			if awaitReflectionDeadline(t, peer.entered).GetListServices() != "*" {
				t.Fatal("real reflection request not received before cancellation")
			}
			closed := make(chan error, 1)
			if kind == "caller" {
				cancel()
			} else {
				go func() { closed <- e.Close() }()
			}
			err := awaitReflectionDeadline(t, result)
			if err == nil || strings.Contains(err.Error(), "reflection timed out") || record.Err() != context.Canceled || context.Cause(record) != context.Canceled {
				t.Fatal("nondeadline cancellation was mislabeled as expiry", err, record.Err())
			}
			if err := awaitReflectionDeadline(t, peer.ended); err != context.Canceled {
				t.Fatal("cancellation did not reach the actual server stream", err)
			}
			awaitReflectionDeadline(t, peer.ended)
			if kind == "caller" {
				go func() { closed <- e.Close() }()
			}
			if err := awaitReflectionDeadline(t, closed); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// This is an owned test clock, not a replacement gRPC implementation. Context
// propagation, HTTP/2 framing, reflection RPC and peer cancellation stay real.
// No testing/synctest network-idle or scheduler-quiescence assumption is used.
// WithoutCancel hides the parent's internal cancelCtx identity while retaining
// ordinary values: derived contexts must propagate this context's own Err/Cause.
// A WithCancelCause wrapper that only overrides Err would incorrectly propagate
// context.Canceled through context.WithCancel's internal parent optimization.
type reflectionDeadlineContext struct {
	context.Context
	deadline      time.Time
	duration, due time.Duration
	done          chan struct{}
	mu            sync.Mutex
	err           error
}

func (c *reflectionDeadlineContext) Deadline() (time.Time, bool) { return c.deadline, true }
func (c *reflectionDeadlineContext) Done() <-chan struct{}       { return c.done }
func (c *reflectionDeadlineContext) Err() error                  { c.mu.Lock(); defer c.mu.Unlock(); return c.err }
func (c *reflectionDeadlineContext) finish(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err == nil {
		c.err = err
		close(c.done)
	}
}

type reflectionDeadlineClock struct {
	mu         sync.Mutex
	elapsed    time.Duration
	records    []*reflectionDeadlineContext
	registered chan *reflectionDeadlineContext
}

func newReflectionDeadlineClock() *reflectionDeadlineClock {
	return &reflectionDeadlineClock{registered: make(chan *reflectionDeadlineContext, 1)}
}
func (clock *reflectionDeadlineClock) withTimeout(parent context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	clock.mu.Lock()
	c := &reflectionDeadlineContext{Context: context.WithoutCancel(parent), deadline: time.Now().Add(d), duration: d, due: clock.elapsed + d, done: make(chan struct{})}
	if deadline, ok := parent.Deadline(); ok && deadline.Before(c.deadline) {
		c.deadline = deadline
	}
	clock.records = append(clock.records, c)
	clock.mu.Unlock()
	stop := context.AfterFunc(parent, func() { c.finish(parent.Err()) })
	if err := parent.Err(); err != nil {
		c.finish(err)
	}
	if d <= 0 {
		c.finish(context.DeadlineExceeded)
	}
	clock.registered <- c
	return c, func() { stop(); c.finish(context.Canceled) }
}
func (clock *reflectionDeadlineClock) advance(d time.Duration) {
	clock.mu.Lock()
	clock.elapsed += d
	now := clock.elapsed
	records := append([]*reflectionDeadlineContext(nil), clock.records...)
	clock.mu.Unlock()
	for _, c := range records {
		if c.due <= now {
			c.finish(context.DeadlineExceeded)
		}
	}
}
func awaitReflectionDeadline[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(5 * time.Second):
		t.Fatal("owned reflection deadline/real peer barrier did not complete")
	}
	var zero T
	return zero
}

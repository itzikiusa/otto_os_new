package clickhouse

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/ClickHouse/ch-go/proto"
	"io"
	"net"
	"github.com/itzikiusa/otto-plugin-connectors/internal/sqlast"
	"strings"
	"sync"
	"testing"
	"time"
)

type nativeTransferParser struct{ sourceRegressionParser }

func (nativeTransferParser) Parse(_ context.Context, _ sqlast.Dialect, sql string) (*sqlast.Document, error) {
	if sql != "SELECT transfer_fixture" {
		return nil, errors.New("unexpected test parser input")
	}
	return &sqlast.Document{ParserVersion: sqlast.ParserVersion, Statements: []sqlast.Statement{{}}}, nil
}
func TestNativeTransferExportRealPeerTypedMultipleBlocks(t *testing.T) {
	address, _ := nativeFixture(t, func(q proto.Query, b *proto.Buffer) {
		if strings.HasPrefix(q.Body, "SET session_timezone") {
			proto.ServerCodeEndOfStream.Encode(b)
			return
		}
		if q.ID != "owned-export" || !strings.Contains(q.Body, "SELECT transfer_fixture") || !strings.Contains(q.Body, "FORMAT Native") {
			t.Error(q.ID, q.Body)
		}
		for _, coefficient := range []int64{1, -1} {
			d := proto.ColDecimal64{proto.Decimal64(coefficient)}
			ticks := proto.ColInt64{10413791999999999}
			fixtureNativeRows(b, proto.Input{{Name: "amount", Data: proto.Alias(&d, "Decimal(18,6)")}, {Name: "at", Data: proto.Alias(&ticks, "DateTime64(6, 'UTC')")}}, 1)
		}
		proto.ServerCodeEndOfStream.Encode(b)
	})
	cfg := httpFixtureConfig(t, address)
	cfg.Params["transport"] = json.RawMessage(`"native"`)
	d, e := New(nativeTransferParser{})
	if e != nil {
		t.Fatal(e)
	}
	seen := []int64{}
	out, e := d.NativeExportBlocks(context.Background(), cfg, NativeExportRequest{Statement: "SELECT transfer_fixture", QueryID: "owned-export"}, func(_ context.Context, b NativeBlock) error {
		if b.Rows == 0 {
			return nil
		}
		v := b.Columns[0].Data.(*NativeColumn).Values.(*proto.ColDecimal64)
		seen = append(seen, int64((*v)[0]))
		if ticks := b.Columns[1].Data.(*NativeColumn).Values.(*proto.ColInt64); (*ticks)[0] != 10413791999999999 {
			t.Fatal("raw late-date ticks changed")
		}
		return nil
	})
	if e != nil || out.Rows == nil || *out.Rows != 2 || out.Bytes != nil || out.Completion != "native-end-of-stream" || len(seen) != 2 || seen[0] != 1 || seen[1] != -1 {
		t.Fatal(out, seen, e)
	}
}
func TestNativeTransferExportLateExceptionNeverReportsCompletion(t *testing.T) {
	address, _ := nativeFixture(t, func(q proto.Query, b *proto.Buffer) {
		if strings.HasPrefix(q.Body, "SET session_timezone") {
			proto.ServerCodeEndOfStream.Encode(b)
			return
		}
		v := proto.ColInt64{1}
		fixtureNativeRows(b, proto.Input{{Name: "value", Data: &v}}, 1)
		fixtureNativeException(b, 159, "owned late exception")
	})
	cfg := httpFixtureConfig(t, address)
	cfg.Params["transport"] = json.RawMessage(`"native"`)
	d, _ := New(nativeTransferParser{})
	seen := 0
	out, e := d.NativeExportBlocks(context.Background(), cfg, NativeExportRequest{Statement: "SELECT transfer_fixture"}, func(context.Context, NativeBlock) error { seen++; return nil })
	if e == nil || !strings.Contains(e.Error(), "owned late exception") || out.Completion != "" || seen != 1 {
		t.Fatal(out, seen, e)
	}
}
func TestNativeTransferExportConsumerFailureCancelsAndJoinsPeer(t *testing.T) {
	address, _ := nativeFixture(t, func(q proto.Query, b *proto.Buffer) {
		if strings.HasPrefix(q.Body, "SET session_timezone") {
			proto.ServerCodeEndOfStream.Encode(b)
			return
		}
		v := proto.ColInt64{1}
		fixtureNativeRows(b, proto.Input{{Name: "value", Data: &v}}, 1)
		proto.ServerCodeEndOfStream.Encode(b)
	})
	cfg := httpFixtureConfig(t, address)
	cfg.Params["transport"] = json.RawMessage(`"native"`)
	d, _ := New(nativeTransferParser{})
	out, e := d.NativeExportBlocks(context.Background(), cfg, NativeExportRequest{Statement: "SELECT transfer_fixture"}, func(context.Context, NativeBlock) error { return errors.New("owned sink refused") })
	if e == nil || !strings.Contains(e.Error(), "owned sink refused") || out.Completion != "" {
		t.Fatal(out, e)
	}
}

// Actual loopback native protocol peer: receives compressed typed INSERT blocks,
// including the initial schema and real input terminator. It is not a DB server.
func nativeImportPeer(t *testing.T, consume func(proto.Query, NativeBlock), lateError bool) string {
	t.Helper()
	ln, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	var workers sync.WaitGroup
	var mu sync.Mutex
	var active net.Conn
	workers.Add(1)
	t.Cleanup(func() {
		ln.Close()
		mu.Lock()
		if active != nil {
			active.Close()
		}
		mu.Unlock()
		workers.Wait()
	})
	go func() {
		defer workers.Done()
		conn, e := ln.Accept()
		if e != nil {
			return
		}
		mu.Lock()
		active = conn
		mu.Unlock()
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(3 * time.Second))
		r := proto.NewReader(conn)
		code, e := r.UVarInt()
		if e != nil || proto.ClientCode(code) != proto.ClientCodeHello {
			t.Error("peer missing hello", e)
			return
		}
		var hello proto.ClientHello
		if e = hello.Decode(r); e != nil {
			t.Error(e)
			return
		}
		var b proto.Buffer
		(&proto.ServerHello{Name: "ClickHouse", Major: 26, Minor: 1, Revision: 54453, Timezone: "UTC"}).EncodeAware(&b, hello.ProtocolVersion)
		if _, e = conn.Write(b.Buf); e != nil {
			return
		}
		var q proto.Query
		for {
			code, e = r.UVarInt()
			if e != nil || proto.ClientCode(code) != proto.ClientCodeQuery {
				t.Error("peer missing query", e)
				return
			}
			if e = q.DecodeAware(r, 54453); e != nil {
				t.Error(e)
				return
			}
			// Every query sends an external-data terminator before execution.
			code, e = r.UVarInt()
			if e != nil || proto.ClientCode(code) != proto.ClientCodeData {
				t.Error("peer missing external terminator", e)
				return
			}
			var data proto.ClientData
			if e = data.DecodeAware(r, 54453); e != nil {
				t.Error(e)
				return
			}
			if q.Compression == proto.CompressionEnabled {
				r.EnableCompression()
			}
			var external proto.Block
			e = external.DecodeBlock(r, 54453, nil)
			r.DisableCompression()
			if e != nil {
				t.Error(e)
				return
			}
			if !strings.HasPrefix(q.Body, "SET session_timezone") {
				break
			}
			b.Reset()
			proto.ServerCodeEndOfStream.Encode(&b)
			if _, e = conn.Write(b.Buf); e != nil {
				return
			}
		}
		readBlock := func(dec proto.Result) (proto.Block, error) {
			var header proto.Block
			code, e := r.UVarInt()
			if e != nil {
				return header, e
			}
			if proto.ClientCode(code) == proto.ClientCodeCancel {
				return header, io.EOF
			}
			if proto.ClientCode(code) == proto.ClientCodeHello {
				next, e := r.UVarInt()
				if e != nil {
					return header, e
				}
				if proto.ClientCode(next) == proto.ClientCodeCancel {
					return header, io.EOF
				}
				return header, errors.New("unexpected prefixed native packet")
			}
			if proto.ClientCode(code) != proto.ClientCodeData {
				return header, errors.New("peer expected Data")
			}
			var data proto.ClientData
			if e = data.DecodeAware(r, 54453); e != nil {
				return header, e
			}
			if q.Compression == proto.CompressionEnabled {
				r.EnableCompression()
			}
			e = header.DecodeBlock(r, 54453, dec)
			r.DisableCompression()
			return header, e
		}
		b.Reset()
		sample := new(proto.ColDecimal64)
		fixtureNativeRows(&b, proto.Input{{Name: "amount", Data: proto.Alias(sample, "Decimal(18,6)")}}, 0)
		response := b.Buf
		if q.Compression == proto.CompressionEnabled {
			response, e = compressedFixturePackets(response)
			if e != nil {
				t.Error(e)
				return
			}
		}
		if _, e = conn.Write(response); e != nil {
			return
		}
		decoder := newNativeBulkResult()
		for {
			header, e := readBlock(decoder)
			if e != nil {
				if !strings.Contains(e.Error(), "closed") && !errors.Is(e, io.EOF) {
					t.Error(e)
				}
				return
			}
			if header.End() {
				break
			}
			consume(q, decoder.Block())
		}
		b.Reset()
		if lateError {
			fixtureNativeException(&b, 159, "owned insert failed after data")
		} else {
			proto.ServerCodeEndOfStream.Encode(&b)
		}
		_, _ = conn.Write(b.Buf)
	}()
	return "http://" + ln.Addr().String()
}
func TestNativeTransferImportTwoBlocksNoEOFDuplicateAndExactSchema(t *testing.T) {
	seen := make(chan int64, 3)
	address := nativeImportPeer(t, func(q proto.Query, b NativeBlock) {
		if q.ID != "owned-import" || !strings.Contains(q.Body, "`db`.`table`") || !strings.Contains(q.Body, "`amount`") {
			t.Error(q.ID, q.Body)
		}
		v := b.Columns[0].Data.(*NativeColumn).Values.(*proto.ColDecimal64)
		for _, n := range *v {
			seen <- int64(n)
		}
	}, false)
	cfg := httpFixtureConfig(t, address)
	cfg.Params["transport"] = json.RawMessage(`"native"`)
	d, _ := New(nativeTransferParser{})
	calls := 0
	producer := func(context.Context) (NativeBlock, error) {
		calls++
		if calls > 2 {
			return NativeBlock{}, io.EOF
		}
		v := proto.ColDecimal64{proto.Decimal64(calls)}
		return NativeBlock{Rows: 1, Columns: proto.Input{{Name: "amount", Data: proto.Alias(&v, "Decimal(18,6)")}}}, nil
	}
	out, e := d.NativeImportBlocks(context.Background(), cfg, NativeImportRequest{Database: "db", Table: "table", Columns: []string{"amount"}, QueryID: "owned-import"}, producer)
	if e != nil || out.Rows == nil || *out.Rows != 2 || out.Completion != "native-end-of-stream" || out.Bytes != nil {
		t.Fatal(out, e)
	}
	if len(seen) != 2 || <-seen != 1 || <-seen != 2 || calls != 3 {
		t.Fatal("EOF repeated final block", len(seen), calls)
	}
}
func TestNativeTransferImportLateExceptionIsNotSuccessful(t *testing.T) {
	address := nativeImportPeer(t, func(proto.Query, NativeBlock) {}, true)
	cfg := httpFixtureConfig(t, address)
	cfg.Params["transport"] = json.RawMessage(`"native"`)
	d, _ := New(nativeTransferParser{})
	calls := 0
	out, e := d.NativeImportBlocks(context.Background(), cfg, NativeImportRequest{Table: "table"}, func(context.Context) (NativeBlock, error) {
		calls++
		if calls > 1 {
			return NativeBlock{}, io.EOF
		}
		v := proto.ColDecimal64{1}
		return NativeBlock{Rows: 1, Columns: proto.Input{{Name: "amount", Data: proto.Alias(&v, "Decimal(18,6)")}}}, nil
	})
	if e == nil || !strings.Contains(e.Error(), "owned insert failed") || out.Completion != "" {
		t.Fatal(out, e)
	}
}
func TestNativeTransferImportRejectsShapeBeforeDial(t *testing.T) {
	d, _ := New(nativeTransferParser{})
	cfg := fixtureConfig(1)
	cfg.Params["transport"] = json.RawMessage(`"native"`)
	v := proto.ColInt64{1}
	if _, e := d.NativeImportBlocks(context.Background(), cfg, NativeImportRequest{Table: "t"}, func(context.Context) (NativeBlock, error) {
		return NativeBlock{Rows: 2, Columns: proto.Input{{Name: "v", Data: &v}}}, nil
	}); e == nil || !strings.Contains(e.Error(), "row") {
		t.Fatal(e)
	}
	called := false
	if _, e := d.NativeImportBlocks(context.Background(), cfg, NativeImportRequest{Table: "t", Settings: map[string]string{"readonly": "0"}}, func(context.Context) (NativeBlock, error) { called = true; return NativeBlock{}, io.EOF }); e == nil || called {
		t.Fatal("owned setting reached source", called, e)
	}
}
func TestNativeTransferEmptyTerminatorDoesNotChangeEstablishedSchema(t *testing.T) {
	d := newNativeBulkResult()
	v := proto.ColInt64{1}
	bulkRoundTrip(t, proto.Input{{Name: "v", Data: &v}}, 1, d)
	var b proto.Buffer
	if e := (proto.Block{}).EncodeBlock(&b, proto.Version, nil); e != nil {
		t.Fatal(e)
	}
	var end proto.Block
	if e := end.DecodeBlock(proto.NewReader(bytes.NewReader(b.Buf)), proto.Version, d); e != nil {
		t.Fatal("empty protocol terminator must not be schema mutation", e)
	}
}

func TestNativeTransferImportAcceptsFinalBlockWithEOFWithoutLoss(t *testing.T) {
	for _, firstEOF := range []bool{false, true} {
		t.Run(map[bool]string{false: "tail", true: "initial"}[firstEOF], func(t *testing.T) {
			seen := make(chan int64, 3)
			address := nativeImportPeer(t, func(_ proto.Query, b NativeBlock) {
				v := b.Columns[0].Data.(*NativeColumn).Values.(*proto.ColDecimal64)
				for _, n := range *v {
					seen <- int64(n)
				}
			}, false)
			cfg := httpFixtureConfig(t, address)
			cfg.Params["transport"] = json.RawMessage(`"native"`)
			d, _ := New(nativeTransferParser{})
			calls := 0
			out, e := d.NativeImportBlocks(context.Background(), cfg, NativeImportRequest{Table: "t"}, func(context.Context) (NativeBlock, error) {
				calls++
				v := proto.ColDecimal64{proto.Decimal64(calls)}
				block := NativeBlock{Rows: 1, Columns: proto.Input{{Name: "amount", Data: proto.Alias(&v, "Decimal(18,6)")}}}
				if firstEOF || calls == 2 {
					return block, io.EOF
				}
				return block, nil
			})
			want := uint64(2)
			if firstEOF {
				want = 1
			}
			if e != nil || out.Rows == nil || *out.Rows != want || len(seen) != int(want) {
				t.Fatal(out, len(seen), e)
			}
		})
	}
}
func TestNativeTransferPreCanceledImportNeverReadsProducer(t *testing.T) {
	d, _ := New(nativeTransferParser{})
	cfg := fixtureConfig(1)
	cfg.Params["transport"] = json.RawMessage(`"native"`)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	called := false
	_, e := d.NativeImportBlocks(ctx, cfg, NativeImportRequest{Table: "t"}, func(context.Context) (NativeBlock, error) { called = true; return NativeBlock{}, io.EOF })
	if called || !errors.Is(e, context.Canceled) {
		t.Fatal("canceled import invoked producer", called, e)
	}
}
func TestNativeTransferCanonicalDecimalAliasSchemaEquivalent(t *testing.T) {
	for _, pair := range [][2]string{{"Decimal64(6)", "Decimal(18, 6)"}, {"Array(Nullable(Decimal128(38)))", "Array(Nullable(Decimal(38,38)))"}} {
		if !bulkSchemaTypeEqual(proto.ColumnType(pair[0]), proto.ColumnType(pair[1])) {
			t.Fatal("physical alias was rejected", pair)
		}
	}
	if bulkSchemaTypeEqual("Decimal(18,6)", "Decimal(18,5)") {
		t.Fatal("scale mismatch accepted")
	}
}

func TestNativeTransferCanceledExportUsesExactOpaqueIDForOwnedControlKill(t *testing.T) {
	killed := make(chan string, 1)
	address, _ := nativeFixture(t, func(q proto.Query, b *proto.Buffer) {
		if strings.HasPrefix(q.Body, "SET session_timezone") {
			proto.ServerCodeEndOfStream.Encode(b)
			return
		}
		if strings.HasPrefix(q.Body, "KILL QUERY") {
			killed <- q.Body
			proto.ServerCodeEndOfStream.Encode(b)
			return
		}
		v := proto.ColInt64{1}
		fixtureNativeRows(b, proto.Input{{Name: "value", Data: &v}}, 1)
	})
	cfg := httpFixtureConfig(t, address)
	cfg.Params["transport"] = json.RawMessage(`"native"`)
	d, _ := New(nativeTransferParser{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	id := "owned*/'opaque"
	out, e := d.NativeExportBlocks(ctx, cfg, NativeExportRequest{Statement: "SELECT transfer_fixture", QueryID: id}, func(context.Context, NativeBlock) error { cancel(); return context.Canceled })
	if !errors.Is(e, context.Canceled) || out.Completion != "" {
		t.Fatal(out, e)
	}
	select {
	case sql := <-killed:
		if !strings.Contains(sql, "query_id = 'owned*/''opaque'") || !strings.Contains(sql, "user = currentUser()") {
			t.Fatal("kill lost exact same-user scope", sql)
		}
	case <-time.After(time.Second):
		t.Fatal("canceled native transfer did not join its exact-ID control kill")
	}
}

func TestNativeTransferCancelWhileWaitingForFirstPacketJoinsControl(t *testing.T) {
	started, killed := make(chan struct{}), make(chan struct{})
	address, _ := nativeFixture(t, func(q proto.Query, b *proto.Buffer) {
		if strings.HasPrefix(q.Body, "SET session_timezone") {
			proto.ServerCodeEndOfStream.Encode(b)
			return
		}
		if strings.HasPrefix(q.Body, "KILL QUERY") {
			close(killed)
			proto.ServerCodeEndOfStream.Encode(b)
			return
		}
		close(started) // Deliberately never send a result or EndOfStream.
	})
	cfg := httpFixtureConfig(t, address)
	cfg.Params["transport"] = json.RawMessage(`"native"`)
	d, _ := New(nativeTransferParser{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	type result struct {
		out RawResult
		err error
	}
	done := make(chan result, 1)
	go func() {
		out, err := d.NativeExportBlocks(ctx, cfg, NativeExportRequest{Statement: "SELECT transfer_fixture"}, func(context.Context, NativeBlock) error {
			return errors.New("unexpected result before cancellation")
		})
		done <- result{out, err}
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("query did not reach owned peer")
	}
	cancel()
	select {
	case got := <-done:
		if !errors.Is(got.err, context.Canceled) || got.out.Completion != "" || got.out.Rows != nil {
			t.Fatal(got.out, got.err)
		}
		select {
		case <-killed:
		default:
			t.Fatal("operation returned before control KILL completed")
		}
	case <-time.After(time.Second):
		t.Fatal("canceled blocked read did not join promptly")
	}
}

func TestNativeTransferProducerFailureNeverReplaysOrCompletes(t *testing.T) {
	seen := make(chan int, 2)
	acknowledged := make(chan struct{}, 1)
	address := nativeImportPeer(t, func(_ proto.Query, b NativeBlock) { seen <- b.Rows; acknowledged <- struct{}{} }, false)
	cfg := httpFixtureConfig(t, address)
	cfg.Params["transport"] = json.RawMessage(`"native"`)
	d, _ := New(nativeTransferParser{})
	calls := 0
	out, e := d.NativeImportBlocks(context.Background(), cfg, NativeImportRequest{Table: "t"}, func(context.Context) (NativeBlock, error) {
		calls++
		if calls > 1 {
			<-acknowledged
			return NativeBlock{}, errors.New("owned producer failed")
		}
		v := proto.ColDecimal64{1}
		return NativeBlock{Rows: 1, Columns: proto.Input{{Name: "amount", Data: proto.Alias(&v, "Decimal(18,6)")}}}, nil
	})
	if e == nil || !strings.Contains(e.Error(), "owned producer failed") || out.Completion != "" || out.Rows != nil || calls != 2 || len(seen) != 1 {
		t.Fatal(out, calls, len(seen), e)
	}
}
func TestNativeTransferImportRejectsChangedScaleAfterFirstBlock(t *testing.T) {
	seen := make(chan int, 2)
	acknowledged := make(chan struct{}, 1)
	address := nativeImportPeer(t, func(_ proto.Query, b NativeBlock) { seen <- b.Rows; acknowledged <- struct{}{} }, false)
	cfg := httpFixtureConfig(t, address)
	cfg.Params["transport"] = json.RawMessage(`"native"`)
	d, _ := New(nativeTransferParser{})
	calls := 0
	out, e := d.NativeImportBlocks(context.Background(), cfg, NativeImportRequest{Table: "t"}, func(context.Context) (NativeBlock, error) {
		calls++
		scale := "6"
		if calls > 1 {
			<-acknowledged
			scale = "5"
		}
		v := proto.ColDecimal64{1}
		return NativeBlock{Rows: 1, Columns: proto.Input{{Name: "amount", Data: proto.Alias(&v, proto.ColumnType("Decimal(18,"+scale+")"))}}}, nil
	})
	if e == nil || !strings.Contains(e.Error(), "schema changed") || out.Completion != "" || calls != 2 || len(seen) != 1 {
		t.Fatal(out, calls, len(seen), e)
	}
}

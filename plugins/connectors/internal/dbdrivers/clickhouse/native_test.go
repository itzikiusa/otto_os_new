package clickhouse

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	chcompress "github.com/ClickHouse/ch-go/compress"
	"net"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	ch "github.com/ClickHouse/ch-go"
	"github.com/ClickHouse/ch-go/proto"
)

// The fixture speaks real native hello/query/data packets on an allocated
// loopback listener; it is deliberately not a ClickHouse process or database.
func nativeFixture(t *testing.T, handler func(proto.Query, *proto.Buffer)) (string, <-chan proto.ClientHello) {
	t.Helper()
	ln, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	hellos := make(chan proto.ClientHello, 4)
	var workers sync.WaitGroup
	var mu sync.Mutex
	connections := map[net.Conn]struct{}{}
	stopped := false
	workers.Add(1)
	t.Cleanup(func() {
		ln.Close()
		mu.Lock()
		stopped = true
		for conn := range connections {
			conn.Close()
		}
		mu.Unlock()
		workers.Wait()
	})
	go func() {
		defer workers.Done()
		for {
			conn, e := ln.Accept()
			if e != nil {
				return
			}
			mu.Lock()
			if stopped {
				mu.Unlock()
				conn.Close()
				return
			}
			connections[conn] = struct{}{}
			workers.Add(1)
			mu.Unlock()
			go func() {
				defer workers.Done()
				defer func() { conn.Close(); mu.Lock(); delete(connections, conn); mu.Unlock() }()
				conn.SetDeadline(time.Now().Add(5 * time.Second))
				r := proto.NewReader(conn)
				code, e := r.UVarInt()
				if e != nil {
					return
				}
				if proto.ClientCode(code) != proto.ClientCodeHello {
					t.Error("not hello")
					return
				}
				var hello proto.ClientHello
				if e = hello.Decode(r); e != nil {
					t.Error(e)
					return
				}
				hellos <- hello
				const revision = 54453
				var b proto.Buffer
				(&proto.ServerHello{Name: "ClickHouse", Major: 23, Minor: 1, Revision: revision, Timezone: "UTC"}).EncodeAware(&b, hello.ProtocolVersion)
				if _, e = conn.Write(b.Buf); e != nil {
					return
				}
				for {
					code, e = r.UVarInt()
					if e != nil {
						return
					}
					if proto.ClientCode(code) == proto.ClientCodeHello {
						// Pinned ch-go0.74.0 cancelQuery initializes Buffer.Buf with one
						// zero byte before appending Cancel. Accept only that exact terminal
						// sequence, not a second hello or an arbitrary unexpected packet.
						next, readErr := r.UVarInt()
						if readErr != nil {
							return
						}
						if proto.ClientCode(next) != proto.ClientCodeCancel {
							t.Errorf("invalid prefixed cancel: %d", next)
						}
						return
					}
					if proto.ClientCode(code) == proto.ClientCodeCancel {
						return
					}
					if proto.ClientCode(code) != proto.ClientCodeQuery {
						t.Errorf("not query: %v", code)
						return
					}
					var q proto.Query
					if e = q.DecodeAware(r, revision); e != nil {
						t.Error(e)
						return
					}
					code, e = r.UVarInt()
					if e != nil {
						return
					}
					if proto.ClientCode(code) != proto.ClientCodeData {
						t.Error("no query data terminator")
						return
					}
					var data proto.ClientData
					if e = data.DecodeAware(r, revision); e != nil {
						t.Error(e)
						return
					}
					var block proto.Block
					if q.Compression == proto.CompressionEnabled {
						r.EnableCompression()
					}
					e = block.DecodeBlock(r, revision, nil)
					r.DisableCompression()
					if e != nil {
						t.Error(e)
						return
					}
					b.Reset()
					handler(q, &b)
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
				}
			}()
		}
	}()
	return "http://" + ln.Addr().String(), hellos
}
func fixtureNativeRows(b *proto.Buffer, cols []proto.InputColumn, rows int) {
	proto.ServerCodeData.Encode(b)
	b.PutString("")
	block := proto.Block{Rows: rows, Columns: len(cols)}
	if e := block.EncodeBlock(b, 54453, cols); e != nil {
		panic(e)
	}
}
func fixtureNativeException(b *proto.Buffer, code int, message string) {
	proto.ServerCodeException.Encode(b)
	(&proto.Exception{Code: proto.Error(code), Name: "DB::Exception", Message: message}).EncodeAware(b, 54453)
}
func TestNativeRealHandshakeSessionSetupAndTypedQuery(t *testing.T) {
	calls := make(chan string, 8)
	address, hellos := nativeFixture(t, func(q proto.Query, b *proto.Buffer) {
		calls <- q.Body
		if strings.Contains(q.Body, "getSetting('readonly')") {
			v := new(proto.ColUInt8)
			v.Append(0)
			fixtureNativeRows(b, []proto.InputColumn{{Name: "mode", Data: v}}, 1)
		} else if q.Body == "SELECT native-fixture" {
			v := new(proto.ColUInt64)
			v.Append(9007199254740993)
			fixtureNativeRows(b, []proto.InputColumn{{Name: "value", Data: v}}, 1)
		}
		proto.ServerCodeEndOfStream.Encode(b)
	})
	cfg := httpFixtureConfig(t, address)
	cfg.Params["__read_only_execution"] = json.RawMessage("true")
	db := "fixture_db"
	password := "fixture-password"
	cfg.Database = &db
	cfg.Password = &password
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	client, e := nativeConnect(ctx, cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer client.Close()
	hello := <-hellos
	if hello.User != "default" || hello.Password != password || hello.Database != db {
		t.Fatal("native auth/database mismatch")
	}
	got, e := nativeQuery(ctx, client, "SELECT native-fixture", nil)
	if e != nil {
		t.Fatal(e)
	}
	if !reflect.DeepEqual(got.Data, [][]any{{"9007199254740993"}}) {
		t.Fatalf("native loss: %#v", got)
	}
	want := []string{"SET session_timezone = 'UTC'", "SELECT toUInt8(getSetting('readonly')) AS mode", "SET readonly=2", "SELECT native-fixture"}
	for _, s := range want {
		if q := <-calls; q != s {
			t.Fatalf("%q != %q", q, s)
		}
	}
}
func TestNativeReadonlyOneRequiresVerifiedTimezone(t *testing.T) {
	for _, timezone := range []string{"UTC", "different"} {
		t.Run(timezone, func(t *testing.T) {
			calls := make(chan string, 5)
			address, _ := nativeFixture(t, func(q proto.Query, b *proto.Buffer) {
				calls <- q.Body
				if strings.HasPrefix(q.Body, "SET session_timezone") {
					fixtureNativeException(b, 164, "Cannot modify setting")
					return
				}
				modes := new(proto.ColUInt8)
				modes.Append(1)
				zones := new(proto.ColStr)
				zones.Append(timezone)
				fixtureNativeRows(b, []proto.InputColumn{{Name: "mode", Data: modes}, {Name: "timezone", Data: zones}}, 1)
				proto.ServerCodeEndOfStream.Encode(b)
			})
			cfg := httpFixtureConfig(t, address)
			cfg.Params["__read_only_execution"] = json.RawMessage("true")
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			client, e := nativeConnect(ctx, cfg)
			if timezone == "UTC" {
				if e != nil {
					t.Fatal(e)
				}
				client.Close()
			} else if e == nil {
				client.Close()
				t.Fatal("accepted mismatched readonly timezone")
			}
			if q := <-calls; !strings.HasPrefix(q, "SET session_timezone") {
				t.Fatal(q)
			}
			if q := <-calls; q != "SELECT toUInt8(getSetting('readonly')) AS mode, timezone() AS timezone" {
				t.Fatal(q)
			}
			select {
			case q := <-calls:
				t.Fatalf("must not downgrade readonly1: %s", q)
			default:
			}
		})
	}
}
func TestNativeLateExceptionIsNotPartialSuccess(t *testing.T) {
	address, _ := nativeFixture(t, func(q proto.Query, b *proto.Buffer) {
		if strings.HasPrefix(q.Body, "SET ") {
			proto.ServerCodeEndOfStream.Encode(b)
			return
		}
		v := new(proto.ColStr)
		v.Append("first")
		fixtureNativeRows(b, []proto.InputColumn{{Name: "v", Data: v}}, 1)
		fixtureNativeException(b, 241, "fixture late memory failure")
	})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	client, e := nativeConnect(ctx, httpFixtureConfig(t, address))
	if e != nil {
		t.Fatal(e)
	}
	defer client.Close()
	_, e = nativeQuery(ctx, client, "SELECT late", nil)
	if e == nil || !strings.Contains(e.Error(), "fixture late memory failure") {
		t.Fatalf("late error lost: %v", e)
	}
}

func TestNativeInteractiveCapDiscardsUnreadSessionAndUncappedRetainsRows(t *testing.T) {
	for _, capped := range []bool{false, true} {
		t.Run(strconv.FormatBool(capped), func(t *testing.T) {
			address, _ := nativeFixture(t, func(q proto.Query, b *proto.Buffer) {
				if strings.HasPrefix(q.Body, "SET ") {
					proto.ServerCodeEndOfStream.Encode(b)
					return
				}
				values := new(proto.ColStr)
				values.AppendArr([]string{"one", "two", "three"})
				fixtureNativeRows(b, []proto.InputColumn{{Name: "v", Data: values}}, 3)
				proto.ServerCodeEndOfStream.Encode(b)
			})
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			client, e := nativeConnect(ctx, httpFixtureConfig(t, address))
			if e != nil {
				t.Fatal(e)
			}
			defer client.Close()
			var cap *uint64
			if capped {
				n := uint64(1)
				cap = &n
			}
			rows, e := nativeQuery(ctx, client, "SELECT cap", cap)
			if e != nil {
				t.Fatal(e)
			}
			if capped {
				if len(rows.Data) != 1 || !rows.Partial || !client.IsClosed() {
					t.Fatalf("cap session leaked: %#v closed=%v", rows, client.IsClosed())
				}
			} else if len(rows.Data) != 3 || rows.Partial || client.IsClosed() {
				t.Fatalf("uncapped incomplete: %#v", rows)
			}
		})
	}
}

func TestNativeHandshakePreservesSourceAbsentAndExplicitEmptyValues(t *testing.T) {
	empty, namedUser, namedDB := "", "fixture-user", "fixture-db"
	for _, c := range []struct {
		name             string
		user, database   *string
		wantUser, wantDB string
	}{{"absent", nil, nil, "default", ""}, {"explicit-empty", &empty, &empty, "", ""}, {"named", &namedUser, &namedDB, namedUser, namedDB}} {
		t.Run(c.name, func(t *testing.T) {
			address, hellos := nativeFixture(t, func(q proto.Query, b *proto.Buffer) { proto.ServerCodeEndOfStream.Encode(b) })
			cfg := httpFixtureConfig(t, address)
			cfg.User = c.user
			cfg.Database = c.database
			client, e := nativeConnect(context.Background(), cfg)
			if e != nil {
				t.Fatal(e)
			}
			defer client.Close()
			hello := <-hellos
			if hello.User != c.wantUser || hello.Database != c.wantDB {
				t.Fatalf("source handshake defaults changed: user=%q db=%q", hello.User, hello.Database)
			}
		})
	}
}
func TestNativeAuxiliaryResultKeepsRegularCallbackForDataOnly(t *testing.T) {
	for _, c := range []struct {
		name          string
		code          proto.ServerCode
		auxiliary     bool
		wantCallbacks int
		wantError     bool
	}{{"opt-in-totals", proto.ServerCodeTotals, true, 1, false}, {"opt-in-extremes", proto.ServerCodeExtremes, true, 1, false}, {"upstream-default-totals", proto.ServerCodeTotals, false, 2, false}, {"upstream-default-extremes", proto.ServerCodeExtremes, false, 1, true}} {
		t.Run(c.name, func(t *testing.T) {
			address, _ := nativeFixture(t, func(q proto.Query, b *proto.Buffer) {
				if strings.HasPrefix(q.Body, "SET ") {
					proto.ServerCodeEndOfStream.Encode(b)
					return
				}
				main := new(proto.ColUInt64)
				main.Append(1)
				fixtureNativeRows(b, []proto.InputColumn{{Name: "n", Data: main}}, 1)
				other := new(proto.ColUInt64)
				other.Append(999)
				c.code.Encode(b)
				b.PutString("")
				if e := (&proto.Block{Rows: 1, Columns: 1}).EncodeBlock(b, 54453, []proto.InputColumn{{Name: "n", Data: other}}); e != nil {
					panic(e)
				}
				proto.ServerCodeEndOfStream.Encode(b)
			})
			cfg := httpFixtureConfig(t, address)
			client, e := nativeConnect(context.Background(), cfg)
			if e != nil {
				t.Fatal(e)
			}
			defer client.Close()
			callbacks := 0
			query := ch.Query{Body: "SELECT fixture", Result: newNativeResult(time.UTC), OnResult: func(context.Context, proto.Block) error { callbacks++; return nil }}
			if c.auxiliary {
				query.AuxiliaryResult = newNativeResult(time.UTC)
			}
			e = client.Do(context.Background(), query)
			if (e != nil) != c.wantError || callbacks != c.wantCallbacks {
				t.Fatalf("auxiliary=%v callbacks=%d err=%v", c.auxiliary, callbacks, e)
			}
		})
	}
}

// Preserve native packet boundaries while compressing only block payloads,
// leaving packet IDs/table names and EOS/Exception outside compressed frames.
func compressedFixturePackets(plain []byte) ([]byte, error) {
	source := bytes.NewReader(plain)
	buffered := bufio.NewReaderSize(source, max(len(plain)+1, 128*1024))
	reader := proto.NewReader(buffered)
	position := func() int { return len(plain) - source.Len() - buffered.Buffered() }
	var out []byte
	compressor := chcompress.NewWriter(chcompress.LevelZero, chcompress.LZ4)
	for position() < len(plain) {
		begin := position()
		code, e := reader.UVarInt()
		if e != nil {
			return nil, e
		}
		switch proto.ServerCode(code) {
		case proto.ServerCodeData, proto.ServerCodeTotals, proto.ServerCodeExtremes:
			if _, e = reader.Str(); e != nil {
				return nil, e
			}
			start := position()
			var block proto.Block
			if e = block.DecodeBlock(reader, 54453, newNativeResult(time.UTC)); e != nil {
				return nil, e
			}
			out = append(out, plain[begin:start]...)
			if e = compressor.Compress(plain[start:position()]); e != nil {
				return nil, e
			}
			out = append(out, compressor.Data...)
		case proto.ServerCodeException:
			var exception proto.Exception
			if e = exception.DecodeAware(reader, 54453); e != nil {
				return nil, e
			}
			out = append(out, plain[begin:position()]...)
		case proto.ServerCodeEndOfStream:
			out = append(out, plain[begin:position()]...)
		default:
			return nil, fmt.Errorf("fixture unhandled native packet %d", code)
		}
	}
	return out, nil
}
func TestNativeUsesSourceDefaultLZ4Compression(t *testing.T) {
	address, _ := nativeFixture(t, func(q proto.Query, b *proto.Buffer) {
		if q.Compression != proto.CompressionEnabled {
			t.Error("source native LZ4 compression not requested")
		}
		proto.ServerCodeEndOfStream.Encode(b)
	})
	client, e := nativeConnect(context.Background(), httpFixtureConfig(t, address))
	if e != nil {
		t.Fatal(e)
	}
	client.Close()
}

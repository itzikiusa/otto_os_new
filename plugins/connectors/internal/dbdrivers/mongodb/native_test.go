package mongodb

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"reflect"
	"sync"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbconfig"
)

func stringPtr(v string) *string { return &v }
func TestClientOptionsPreserveURIPrecedenceAndSourceBounds(t *testing.T) {
	cfg := dbconfig.ResolvedConfig{Host: "ignored.invalid", Port: 99, User: stringPtr("ignored"), Password: stringPtr("p@ss/w"), TLS: dbconfig.TLSConfig{Mode: dbconfig.Required, Verify: false}, Params: map[string]json.RawMessage{"conn_string": json.RawMessage(`"mongodb://u:{secret}@127.0.0.1:27017/app?authSource=auth&tls=false&connectTimeoutMS=123&serverSelectionTimeoutMS=456&maxIdleTimeMS=789&compressors=zlib"`)}}
	opts, err := clientOptions(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(opts.Hosts, []string{"127.0.0.1:27017"}) || opts.Auth.Username != "u" || opts.Auth.Password != "p@ss/w" || opts.Auth.AuthSource != "auth" || opts.TLSConfig != nil || *opts.ConnectTimeout != 123*time.Millisecond || *opts.ServerSelectionTimeout != 456*time.Millisecond || *opts.MaxConnIdleTime != 789*time.Millisecond || !reflect.DeepEqual(opts.Compressors, []string{"zlib"}) {
		t.Fatalf("URI settings overwritten (credentials omitted)")
	}
	base := dbconfig.ResolvedConfig{Host: "127.0.0.1", Port: 27017, Params: map[string]json.RawMessage{}}
	opts, err = clientOptions(base)
	if err != nil {
		t.Fatal(err)
	}
	if *opts.ConnectTimeout != 8*time.Second || *opts.ServerSelectionTimeout != 8*time.Second || *opts.MaxConnIdleTime != 300*time.Second || !reflect.DeepEqual(opts.Compressors, []string{"zstd", "snappy", "zlib"}) || *opts.AppName != "otto-dbviewer" {
		t.Fatal("source defaults missing")
	}
	base.Params["__socks_port"] = json.RawMessage("1080")
	opts, err = clientOptions(base)
	if err != nil {
		t.Fatal(err)
	}
	if *opts.ConnectTimeout != 15*time.Second || opts.Dialer == nil {
		t.Fatal("tunnel topology routing missing")
	}
	// Presence selects the source tunnel timeout, but only an unsigned
	// integer value creates a proxy. JSON null is not the integer zero.
	base.Params["__socks_port"] = json.RawMessage("null")
	opts, err = clientOptions(base)
	if err != nil {
		t.Fatal(err)
	}
	if *opts.ConnectTimeout != 15*time.Second || opts.Dialer != nil {
		t.Fatal("null SOCKS hint became a proxy")
	}
	base.Params = map[string]json.RawMessage{"conn_string": json.RawMessage(`"mongodb://127.0.0.1:27017/?compressors=zlib&connectTimeoutMS=0"`)}
	opts, err = clientOptions(base)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(opts.Compressors, []string{"zlib"}) || *opts.ConnectTimeout != 0 {
		t.Fatal("explicit URI settings replaced")
	}
	base.Params["conn_string"] = json.RawMessage(`"mongodb://127.0.0.1:27017/?compressors="`)
	if _, err := clientOptions(base); err == nil {
		t.Fatal("source rejects an empty compressor name")
	}
}

// Private wire fixture: native client actually negotiates MongoDB handshake and
// sends OP_MSG listDatabases/buildInfo. It never connects to a real DB/profile.
func TestNativeProbeUsesListDatabaseNamesAndBestEffortBuildInfo(t *testing.T) {
	for _, deny := range []bool{false, true} {
		t.Run(fmt.Sprint(deny), func(t *testing.T) {
			fixture := startMongoWire(t, deny)
			cfg := dbconfig.ResolvedConfig{Host: "127.0.0.1", Port: fixture.port, Params: map[string]json.RawMessage{}}
			opts, err := clientOptions(cfg)
			if err != nil {
				t.Fatal(err)
			}
			client, err := mongo.Connect(opts)
			if err != nil {
				t.Fatal(err)
			}
			defer client.Disconnect(context.Background())
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			result, err := probeNative(ctx, client)
			if err != nil {
				t.Fatal(err)
			}
			if deny {
				if result.OK || result.LatencyMS != nil || result.ServerVersion != nil {
					t.Fatal(result)
				}
			} else {
				if !result.OK || result.Message != "connected" || result.ServerVersion == nil || *result.ServerVersion != "8.fixture" {
					t.Fatal(result)
				}
			}
			fixture.mu.Lock()
			defer fixture.mu.Unlock()
			if !fixture.seen["listDatabases"] {
				t.Fatal("probe skipped native auth/catalog roundtrip")
			}
			if !deny && !fixture.seen["buildInfo"] {
				t.Fatal("probe skipped optional version")
			}
		})
	}
}

type mongoWire struct {
	listener    net.Listener
	port        uint16
	mu          sync.Mutex
	seen        map[string]bool
	deny        bool
	connections map[net.Conn]bool
	wg          sync.WaitGroup
	commands    []bson.D
	reply       func(bson.D) bson.D
}

func startMongoWire(t *testing.T, deny bool) *mongoWire {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	return startMongoWireListener(t, listener, deny)
}
func startMongoWireListener(t *testing.T, listener net.Listener, deny bool) *mongoWire {
	t.Helper()
	fixture := &mongoWire{listener: listener, port: uint16(listener.Addr().(*net.TCPAddr).Port), deny: deny, seen: map[string]bool{}, connections: map[net.Conn]bool{}}
	fixture.wg.Add(1)
	go func() {
		defer fixture.wg.Done()
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			fixture.mu.Lock()
			fixture.connections[conn] = true
			fixture.mu.Unlock()
			fixture.wg.Add(1)
			go fixture.serve(conn)
		}
	}()
	t.Cleanup(func() {
		listener.Close()
		fixture.mu.Lock()
		for conn := range fixture.connections {
			conn.Close()
		}
		fixture.mu.Unlock()
		fixture.wg.Wait()
	})
	return fixture
}
func (f *mongoWire) serve(conn net.Conn) {
	defer f.wg.Done()
	defer conn.Close()
	defer func() { f.mu.Lock(); delete(f.connections, conn); f.mu.Unlock() }()
	for {
		header := make([]byte, 16)
		if _, err := io.ReadFull(conn, header); err != nil {
			return
		}
		length := binary.LittleEndian.Uint32(header)
		if length < 21 || length > 4*1024*1024 {
			return
		}
		body := make([]byte, int(length)-16)
		if _, err := io.ReadFull(conn, body); err != nil {
			return
		}
		opcode := binary.LittleEndian.Uint32(header[12:])
		var raw []byte
		switch opcode {
		case 2004:
			i := 4
			for i < len(body) && body[i] != 0 {
				i++
			}
			if i+9 > len(body) {
				return
			}
			raw = body[i+9:]
		case 2013:
			if body[4] != 0 {
				return
			}
			raw = body[5:]
		default:
			return
		}
		var command bson.D
		if len(raw) < 4 {
			return
		}
		documentSize := int(binary.LittleEndian.Uint32(raw))
		if documentSize > len(raw) || documentSize < 5 {
			return
		}
		if bson.Unmarshal(raw[:documentSize], &command) != nil || len(command) == 0 {
			return
		}
		// Native write batches use OP_MSG document-sequence sections (kind1),
		// not embedded arrays. Decode the real framing for command assertions.
		if opcode == 2013 {
			remaining := raw[documentSize:]
			for len(remaining) > 0 {
				if remaining[0] != 1 || len(remaining) < 6 {
					return
				}
				size := int(binary.LittleEndian.Uint32(remaining[1:]))
				if size < 5 || size+1 > len(remaining) {
					return
				}
				section := remaining[5 : size+1]
				end := 0
				for end < len(section) && section[end] != 0 {
					end++
				}
				if end == len(section) {
					return
				}
				identifier := string(section[:end])
				documents := bson.A{}
				payload := section[end+1:]
				for len(payload) > 0 {
					if len(payload) < 4 {
						return
					}
					n := int(binary.LittleEndian.Uint32(payload))
					if n < 5 || n > len(payload) {
						return
					}
					var doc bson.D
					if bson.Unmarshal(payload[:n], &doc) != nil {
						return
					}
					documents = append(documents, doc)
					payload = payload[n:]
				}
				command = append(command, bson.E{Key: identifier, Value: documents})
				remaining = remaining[size+1:]
			}
		}
		name := command[0].Key
		f.mu.Lock()
		f.seen[name] = true
		f.commands = append(f.commands, command)
		customReply := f.reply
		f.mu.Unlock()
		reply := bson.D{{Key: "ok", Value: float64(1)}}
		switch name {
		case "isMaster", "ismaster", "hello":
			reply = append(reply, bson.E{Key: "isWritablePrimary", Value: true}, bson.E{Key: "helloOk", Value: true}, bson.E{Key: "minWireVersion", Value: int32(0)}, bson.E{Key: "maxWireVersion", Value: int32(25)}, bson.E{Key: "maxBsonObjectSize", Value: int32(16777216)}, bson.E{Key: "maxMessageSizeBytes", Value: int32(48000000)}, bson.E{Key: "maxWriteBatchSize", Value: int32(100000)})
		case "listDatabases":
			if f.deny {
				reply = bson.D{{Key: "ok", Value: float64(0)}, {Key: "code", Value: int32(13)}, {Key: "errmsg", Value: "not authorized fixture"}}
			} else {
				reply = append(reply, bson.E{Key: "databases", Value: bson.A{bson.D{{Key: "name", Value: "fixture"}}}})
			}
		case "buildInfo":
			reply = append(reply, bson.E{Key: "version", Value: "8.fixture"})
		}
		if customReply != nil && name != "hello" && name != "isMaster" && name != "ismaster" {
			reply = customReply(command)
		}
		encoded, err := bson.Marshal(reply)
		if err != nil {
			return
		}
		var response []byte
		if opcode == 2004 {
			response = make([]byte, 36)
			binary.LittleEndian.PutUint32(response[12:], 1)
			binary.LittleEndian.PutUint32(response[32:], 1)
		} else {
			response = make([]byte, 21)
			binary.LittleEndian.PutUint32(response[12:], 2013)
		}
		response = append(response, encoded...)
		binary.LittleEndian.PutUint32(response, uint32(len(response)))
		binary.LittleEndian.PutUint32(response[8:], binary.LittleEndian.Uint32(header[4:]))
		if _, err = conn.Write(response); err != nil {
			return
		}
	}
}

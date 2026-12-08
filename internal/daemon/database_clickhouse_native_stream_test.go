package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	chcompress "github.com/ClickHouse/ch-go/compress"
	"github.com/ClickHouse/ch-go/proto"
	"otto/internal/access"
	"otto/internal/connectionsrepo"
	"otto/internal/dbdrivers/testwire"
	"otto/internal/secrets"
	"otto/internal/state"
	"otto/internal/workspaces"
)

type syntheticChGoPeer struct {
	server           *testwire.Server
	expectedUser     string
	expectedPassword string
	expectedDB       string
	hellos           atomic.Int32
	lz4Queries       atomic.Int32
	readonlyTwoHits  atomic.Int32
	blocksDelivered  atomic.Int32
	mu               sync.Mutex
	queries          []string
}

func startSyntheticChGoPeer(t *testing.T, user, password, db string) *syntheticChGoPeer {
	t.Helper()
	p := &syntheticChGoPeer{expectedUser: user, expectedPassword: password, expectedDB: db}
	p.server = testwire.Listen(t, func(c net.Conn) { p.serve(c) })
	return p
}

func chGoAppendBlock(out *[]byte, compressed bool, cols []proto.InputColumn, rows int) error {
	const rev = 54453
	var header proto.Buffer
	proto.ServerCodeData.Encode(&header)
	header.PutString("")
	*out = append(*out, header.Buf...)
	var blkBuf proto.Buffer
	block := proto.Block{Rows: rows, Columns: len(cols)}
	if err := block.EncodeBlock(&blkBuf, rev, cols); err != nil {
		return err
	}
	if compressed {
		cw := chcompress.NewWriter(chcompress.LevelZero, chcompress.LZ4)
		if err := cw.Compress(blkBuf.Buf); err != nil {
			return err
		}
		*out = append(*out, cw.Data...)
	} else {
		*out = append(*out, blkBuf.Buf...)
	}
	return nil
}

func (p *syntheticChGoPeer) serve(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	const rev = 54453
	r := proto.NewReader(conn)
	code, err := r.UVarInt()
	if err != nil || proto.ClientCode(code) != proto.ClientCodeHello {
		return
	}
	var hello proto.ClientHello
	if hello.Decode(r) != nil {
		return
	}
	if hello.User != p.expectedUser || hello.Password != p.expectedPassword || hello.Database != p.expectedDB {
		var b proto.Buffer
		proto.ServerCodeException.Encode(&b)
		(&proto.Exception{Code: proto.Error(516), Name: "DB::Exception", Message: "Authentication failed"}).EncodeAware(&b, rev)
		_, _ = conn.Write(b.Buf)
		return
	}
	p.hellos.Add(1)
	var b proto.Buffer
	(&proto.ServerHello{Name: "ClickHouse", Major: 24, Minor: 8, Revision: rev, Timezone: "UTC"}).EncodeAware(&b, hello.ProtocolVersion)
	if _, err := conn.Write(b.Buf); err != nil {
		return
	}
	for {
		code, err := r.UVarInt()
		if err != nil {
			return
		}
		if proto.ClientCode(code) == proto.ClientCodeHello {
			_, _ = r.UVarInt()
			return
		}
		if proto.ClientCode(code) == proto.ClientCodeCancel {
			return
		}
		if proto.ClientCode(code) != proto.ClientCodeQuery {
			return
		}
		var q proto.Query
		if q.DecodeAware(r, rev) != nil {
			return
		}
		if q.Compression == proto.CompressionEnabled {
			p.lz4Queries.Add(1)
		}
		code, err = r.UVarInt()
		if err != nil || proto.ClientCode(code) != proto.ClientCodeData {
			return
		}
		var data proto.ClientData
		if data.DecodeAware(r, rev) != nil {
			return
		}
		var emptyBlk proto.Block
		if q.Compression == proto.CompressionEnabled {
			r.EnableCompression()
		}
		err = emptyBlk.DecodeBlock(r, rev, nil)
		r.DisableCompression()
		if err != nil {
			return
		}

		p.mu.Lock()
		p.queries = append(p.queries, q.Body)
		p.mu.Unlock()

		var resp []byte
		comp := q.Compression == proto.CompressionEnabled
		switch {
		case strings.Contains(q.Body, "getSetting('readonly')"):
			modes := new(proto.ColUInt8)
			modes.Append(0)
			if chGoAppendBlock(&resp, comp, []proto.InputColumn{{Name: "mode", Data: modes}}, 1) != nil {
				return
			}
		case q.Body == "SET readonly=2":
			p.readonlyTwoHits.Add(1)
		case strings.Contains(q.Body, "SELECT fixture"):
			id1 := new(proto.ColUInt64)
			id1.Append(9007199254740993)
			id1.Append(2)
			lbl1 := new(proto.ColStr)
			lbl1.Append("block-one-a")
			lbl1.Append("block-one-b")
			if chGoAppendBlock(&resp, comp, []proto.InputColumn{{Name: "id", Data: id1}, {Name: "label", Data: lbl1}}, 2) != nil {
				return
			}
			p.blocksDelivered.Add(1)

			id2 := new(proto.ColUInt64)
			id2.Append(3)
			lbl2 := new(proto.ColStr)
			lbl2.Append("block-two-c")
			if chGoAppendBlock(&resp, comp, []proto.InputColumn{{Name: "id", Data: id2}, {Name: "label", Data: lbl2}}, 1) != nil {
				return
			}
			p.blocksDelivered.Add(1)
		}
		var eos proto.Buffer
		proto.ServerCodeEndOfStream.Encode(&eos)
		resp = append(resp, eos.Buf...)
		if _, err := conn.Write(resp); err != nil {
			return
		}
	}
}

func TestIntegratedConnectorsClickHouseNativeChGoStreamingProof(t *testing.T) {
	t.Parallel()
	const user = "ch_native_reader"
	const secret = "fixture-ch-native-secret"
	const dbName = "telemetry"

	peer := startSyntheticChGoPeer(t, user, secret, dbName)

	f := integrated(t, func(_ *state.Store, o *BootOptions) {
		o.Secrets = secrets.NewFileStore(t.TempDir())
		o.sqlWorkerStart = recordedClickHouseSQLWorker(t)
	})
	handler := f.app.handler
	ctx := context.Background()

	root, rootToken := seedAccount(t, f, "chnative-root", true)
	ws, err := workspaces.New(f.store).Create(ctx, "Connectors CH Native", t.TempDir(), root.ID)
	if err != nil {
		t.Fatal(err)
	}

	createBody := fmt.Sprintf(`{"name":"Saved ClickHouse Native","kind":"clickhouse","params":{"host":"127.0.0.1","port":%d,"transport":"native","user":%q,"database":%q},"secret":%q,"read_only":true}`, peer.server.Port(), user, dbName, secret)
	w := call(t, handler, "POST", "/api/v1/workspaces/"+ws.ID+"/connections", createBody, rootToken, nil)
	status(t, w, 200)
	if strings.Contains(w.Body.String(), secret) {
		t.Fatalf("native clickhouse create leaked raw secret: %s", w.Body.String())
	}
	var saved connectionsrepo.Connection
	if err := json.Unmarshal(w.Body.Bytes(), &saved); err != nil {
		t.Fatal(err, w.Body.String())
	}
	pol, err := access.NewResourceAccessRepo(f.store).GetPolicy(ctx, access.Connection, saved.ID)
	if err != nil || pol.Mode != access.Enforced {
		t.Fatalf("saved native clickhouse must retain enforced policy: %+v err=%v", pol, err)
	}

	w = call(t, handler, "GET", "/api/v1/workspaces/"+ws.ID+"/connections", "", rootToken, nil)
	status(t, w, 200)
	if !strings.Contains(w.Body.String(), `"transport":"native"`) {
		t.Fatalf("saved native profile mode lost: %s", w.Body.String())
	}

	w = call(t, handler, "POST", "/api/v1/connections/"+saved.ID+"/db/query", `{"statement":"SELECT fixture","max_rows":2,"node":"db:telemetry","read_only":true}`, rootToken, nil)
	status(t, w, 200)
	var resp struct {
		Rows        [][]any `json:"rows"`
		Truncated   bool    `json:"truncated"`
		AutoLimited *uint64 `json:"auto_limited"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err, w.Body.String())
	}
	if len(resp.Rows) != 2 || resp.Rows[0][0] != "9007199254740993" || resp.Rows[0][1] != "block-one-a" || !resp.Truncated || resp.AutoLimited == nil || *resp.AutoLimited != 2 {
		t.Fatalf("unexpected ch-go native streamed result: %+v raw=%s", resp, w.Body.String())
	}
	if peer.hellos.Load() != 1 || peer.lz4Queries.Load() < 3 || peer.readonlyTwoHits.Load() != 1 || peer.blocksDelivered.Load() != 2 {
		t.Fatalf("expected ch-go native LZ4 + readonly=2 + 2 streamed blocks: hellos=%d lz4=%d ro2=%d blocks=%d", peer.hellos.Load(), peer.lz4Queries.Load(), peer.readonlyTwoHits.Load(), peer.blocksDelivered.Load())
	}
}

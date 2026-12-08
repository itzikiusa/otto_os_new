package daemon

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ClickHouse/ch-go/proto"
	"go.mongodb.org/mongo-driver/v2/bson"
	"otto/internal/access"
	"otto/internal/connectionsrepo"
	"otto/internal/dbdrivers/testwire"
	"otto/internal/secrets"
	"otto/internal/state"
	"otto/internal/workspaces"
)

func decodeChGoQueryAndEmptyData(r *proto.Reader, rev int) (proto.Query, bool) {
	var q proto.Query
	if q.DecodeAware(r, rev) != nil {
		return q, false
	}
	code, err := r.UVarInt()
	if err != nil || proto.ClientCode(code) != proto.ClientCodeData {
		return q, false
	}
	var data proto.ClientData
	if data.DecodeAware(r, rev) != nil {
		return q, false
	}
	var emptyBlk proto.Block
	if q.Compression == proto.CompressionEnabled {
		r.EnableCompression()
	}
	err = emptyBlk.DecodeBlock(r, rev, nil)
	r.DisableCompression()
	return q, err == nil
}

// TestIntegratedConnectorsClickHouseNativeSchemaAndScopedCountsPushdown proves
// ClickHouse native (ch-go) schema root, schema children, and POST /db/schema/counts
// pushdown (single scoped system.tables IN (...) query capped at 64 labels) plus
// fail-closed 403 scoped denial on out-of-scope db:restricted with 0 wire hits.
func TestIntegratedConnectorsClickHouseNativeSchemaAndScopedCountsPushdown(t *testing.T) {
	t.Parallel()
	const (
		user   = "ch_schema_user"
		secret = "fixture-ch-schema-secret"
		dbName = "analytics"
	)
	var countsQueries, fullTableScans, restrictedHits atomic.Int32
	var mu sync.Mutex
	var lastCountsSQL string

	peer := testwire.Listen(t, func(conn net.Conn) {
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
		const rev = 54453
		r := proto.NewReader(conn)
		code, err := r.UVarInt()
		if err != nil || proto.ClientCode(code) != proto.ClientCodeHello {
			return
		}
		var hello proto.ClientHello
		if hello.Decode(r) != nil || hello.User != user || hello.Password != secret {
			return
		}
		var hb proto.Buffer
		(&proto.ServerHello{Name: "ClickHouse", Major: 24, Minor: 8, Revision: rev, Timezone: "UTC"}).EncodeAware(&hb, hello.ProtocolVersion)
		if _, err := conn.Write(hb.Buf); err != nil {
			return
		}
		for {
			code, err := r.UVarInt()
			if err != nil || proto.ClientCode(code) == proto.ClientCodeCancel {
				return
			}
			if proto.ClientCode(code) != proto.ClientCodeQuery {
				return
			}
			q, ok := decodeChGoQueryAndEmptyData(r, rev)
			if !ok {
				return
			}
			if strings.Contains(q.Body, "restricted") {
				restrictedHits.Add(1)
			}
			var resp []byte
			comp := q.Compression == proto.CompressionEnabled
			switch {
			case strings.Contains(q.Body, "FROM system.databases"):
				col := &proto.ColStr{}
				col.Append("analytics")
				col.Append("restricted")
				_ = chGoAppendBlock(&resp, comp, []proto.InputColumn{{Name: "name", Data: col}}, 2)
			case strings.Contains(q.Body, "total_rows FROM system.tables") && strings.Contains(q.Body, "name IN ("):
				countsQueries.Add(1)
				mu.Lock()
				lastCountsSQL = q.Body
				mu.Unlock()
				names := &proto.ColStr{}
				totals := &proto.ColUInt64{}
				names.Append("events")
				totals.Append(12500)
				names.Append("metrics")
				totals.Append(42)
				_ = chGoAppendBlock(&resp, comp, []proto.InputColumn{
					{Name: "name", Data: names},
					{Name: "total_rows", Data: totals},
				}, 2)
			case strings.Contains(q.Body, "SELECT name, engine FROM system.tables"):
				fullTableScans.Add(1)
				names := &proto.ColStr{}
				engines := &proto.ColStr{}
				names.Append("events")
				engines.Append("MergeTree")
				names.Append("metrics")
				engines.Append("MergeTree")
				_ = chGoAppendBlock(&resp, comp, []proto.InputColumn{
					{Name: "name", Data: names},
					{Name: "engine", Data: engines},
				}, 2)
			}
			var eos proto.Buffer
			proto.ServerCodeEndOfStream.Encode(&eos)
			resp = append(resp, eos.Buf...)
			if _, err := conn.Write(resp); err != nil {
				return
			}
		}
	})

	f := integrated(t, func(_ *state.Store, o *BootOptions) {
		o.Secrets = secrets.NewFileStore(t.TempDir())
		o.sqlWorkerStart = recordedClickHouseSQLWorker(t)
	})
	handler := f.app.handler
	ctx := context.Background()

	root, rootToken := seedAccount(t, f, "ch278-schema-root", true)
	scoped, scopedToken := seedAccount(t, f, "ch278-schema-scoped", false)
	if err := access.NewGrantsRepo(f.store).SetGrants(ctx, scoped.ID, []access.Grant{{Feature: access.Database, Capability: access.View}}); err != nil {
		t.Fatal(err)
	}
	ws, err := workspaces.New(f.store).Create(ctx, "CH Native Schema Counts", t.TempDir(), root.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := workspaces.New(f.store).SetMember(ctx, ws.ID, scoped.ID, workspaces.Viewer); err != nil {
		t.Fatal(err)
	}

	createBody := fmt.Sprintf(`{"name":"Saved CH Native Schema","kind":"clickhouse","params":{"host":"127.0.0.1","port":%d,"transport":"native","user":%q,"database":%q},"secret":%q,"read_only":true}`, peer.Port(), user, dbName, secret)
	cr := call(t, handler, "POST", "/api/v1/workspaces/"+ws.ID+"/connections", createBody, rootToken, nil)
	status(t, cr, 200)
	var saved connectionsrepo.Connection
	if err := json.Unmarshal(cr.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}

	// Grant scoped viewer db_browse ONLY on analytics (NOT restricted).
	repo := access.NewResourceAccessRepo(f.store)
	pol, err := repo.GetPolicy(ctx, access.Connection, saved.ID)
	if err != nil {
		t.Fatal(err)
	}
	analyticsOnly := []string{"analytics"}
	pol.Rules = append(pol.Rules,
		access.AccessRule{ID: "ch278-discover", SubjectKind: access.SubjectUser, SubjectID: scoped.ID, Effect: access.Allow, Operations: []string{"discover"}},
		access.AccessRule{ID: "ch278-analytics", SubjectKind: access.SubjectUser, SubjectID: scoped.ID, Effect: access.Allow, Operations: []string{"db_browse", "db_query"}, Children: &analyticsOnly},
	)
	if _, err := repo.PutPolicy(ctx, pol, pol.Revision, access.AccessActor{RealUserID: root.ID}); err != nil {
		t.Fatal(err)
	}

	// 1. Out-of-scope db:restricted fails closed with 403 and 0 wire hits even with labels:[].
	wDenied := call(t, handler, "POST", "/api/v1/connections/"+saved.ID+"/db/schema/counts", `{"path":"db:restricted","labels":[]}`, scopedToken, nil)
	status(t, wDenied, 403)
	if restrictedHits.Load() != 0 {
		t.Fatalf("denied ClickHouse schema/counts hit wire: %d", restrictedHits.Load())
	}

	// 2. Permitted db:analytics with 65 unique labels + 1 duplicate pushes down a single
	//    system.tables IN (...) query capped strictly at 64 labels (t_65 excluded) and 0 full scans.
	labels := make([]string, 0, 66)
	labels = append(labels, "events", "events", "metrics")
	for i := 3; i <= 65; i++ {
		labels = append(labels, fmt.Sprintf("t_%02d", i))
	}
	reqBytes, _ := json.Marshal(map[string]any{"path": "db:analytics", "labels": labels})
	wCounts := call(t, handler, "POST", "/api/v1/connections/"+saved.ID+"/db/schema/counts", string(reqBytes), scopedToken, nil)
	status(t, wCounts, 200)
	if countsQueries.Load() != 1 || fullTableScans.Load() != 0 {
		t.Fatalf("expected 1 pushed-down counts query and 0 full scans; got counts=%d full=%d", countsQueries.Load(), fullTableScans.Load())
	}
	mu.Lock()
	sqlSeen := lastCountsSQL
	mu.Unlock()
	if strings.Contains(sqlSeen, "'t_65'") {
		t.Fatalf("65th unique label leaked into pushed-down ClickHouse IN clause: %s", sqlSeen)
	}
	var payload struct {
		Counts []struct {
			Label  string `json:"label"`
			Detail string `json:"detail"`
		} `json:"counts"`
	}
	if err := json.Unmarshal(wCounts.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Counts) != 2 || payload.Counts[0].Label != "events" || payload.Counts[1].Label != "metrics" {
		t.Fatalf("unexpected ClickHouse pushed-down counts: %s", wCounts.Body.String())
	}
}

// TestIntegratedConnectorsClickHouseNativeFirstUseCancelAndSaveProfileProof verifies
// first-use native ch-go query cancellation via POST /db/cancel -> killNative
// (KILL QUERY WHERE over independent control connection) plus cross-user cancel denial.
func TestIntegratedConnectorsClickHouseNativeFirstUseCancelAndSaveProfileProof(t *testing.T) {
	t.Parallel()
	const (
		user   = "ch_first_cancel"
		secret = "fixture-ch-first-cancel"
		dbName = "telemetry"
	)
	heldStarted := make(chan struct{})
	killSeen := make(chan struct{})
	var killHits atomic.Int32
	var startOnce, killOnce atomic.Bool

	peer := testwire.Listen(t, func(conn net.Conn) {
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
		const rev = 54453
		r := proto.NewReader(conn)
		code, err := r.UVarInt()
		if err != nil || proto.ClientCode(code) != proto.ClientCodeHello {
			return
		}
		var hello proto.ClientHello
		if hello.Decode(r) != nil || hello.User != user || hello.Password != secret {
			return
		}
		var b proto.Buffer
		(&proto.ServerHello{Name: "ClickHouse", Major: 24, Minor: 8, Revision: rev, Timezone: "UTC"}).EncodeAware(&b, hello.ProtocolVersion)
		if _, err := conn.Write(b.Buf); err != nil {
			return
		}
		for {
			code, err := r.UVarInt()
			if err != nil || proto.ClientCode(code) == proto.ClientCodeCancel {
				return
			}
			if proto.ClientCode(code) != proto.ClientCodeQuery {
				return
			}
			q, ok := decodeChGoQueryAndEmptyData(r, rev)
			if !ok {
				return
			}
			var resp []byte
			comp := q.Compression == proto.CompressionEnabled
			switch {
			case strings.Contains(q.Body, "KILL QUERY WHERE"):
				killHits.Add(1)
				if killOnce.CompareAndSwap(false, true) {
					close(killSeen)
				}
				var eof proto.Buffer
				proto.ServerCodeEndOfStream.Encode(&eof)
				resp = append(resp, eof.Buf...)
			case strings.Contains(q.Body, "getSetting('readonly')"):
				col := &proto.ColUInt8{}
				col.Append(0)
				_ = chGoAppendBlock(&resp, comp, []proto.InputColumn{{Name: "mode", Data: col}}, 1)
				var eof proto.Buffer
				proto.ServerCodeEndOfStream.Encode(&eof)
				resp = append(resp, eof.Buf...)
			case strings.Contains(q.Body, "SELECT fixture"):
				if startOnce.CompareAndSwap(false, true) {
					close(heldStarted)
				}
				select {
				case <-killSeen:
				case <-time.After(4 * time.Second):
				}
				var exc proto.Buffer
				proto.ServerCodeException.Encode(&exc)
				(&proto.Exception{Code: proto.Error(394), Name: "DB::Exception", Message: "Query was cancelled"}).EncodeAware(&exc, rev)
				resp = append(resp, exc.Buf...)
			default:
				var eof proto.Buffer
				proto.ServerCodeEndOfStream.Encode(&eof)
				resp = append(resp, eof.Buf...)
			}
			if _, err := conn.Write(resp); err != nil {
				return
			}
		}
	})

	f := integrated(t, func(_ *state.Store, o *BootOptions) {
		o.Secrets = secrets.NewFileStore(t.TempDir())
		o.sqlWorkerStart = recordedClickHouseSQLWorker(t)
	})
	handler := f.app.handler
	ctx := context.Background()

	root, rootToken := seedAccount(t, f, "ch28-root", true)
	other, otherToken := seedAccount(t, f, "ch28-other", false)
	ws, err := workspaces.New(f.store).Create(ctx, "Connectors CH First-Use Cancel", t.TempDir(), root.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := workspaces.New(f.store).SetMember(ctx, ws.ID, other.ID, workspaces.Viewer); err != nil {
		t.Fatal(err)
	}

	createBody := fmt.Sprintf(`{"name":"Saved CH Native Cancel","kind":"clickhouse","params":{"host":"127.0.0.1","port":%d,"transport":"native","user":%q,"database":%q},"secret":%q,"read_only":true}`, peer.Port(), user, dbName, secret)
	cr := call(t, handler, "POST", "/api/v1/workspaces/"+ws.ID+"/connections", createBody, rootToken, nil)
	status(t, cr, 200)
	var conn struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(cr.Body.Bytes(), &conn); err != nil {
		t.Fatal(err)
	}

	done := make(chan int, 1)
	go func() {
		res := call(t, handler, "POST", "/api/v1/connections/"+conn.ID+"/db/query", `{"statement":"SELECT fixture","query_id":"ch-first-cancel-1","max_rows":10,"node":"db:telemetry","read_only":true}`, rootToken, nil)
		done <- res.Code
	}()
	select {
	case <-heldStarted:
	case <-time.After(4 * time.Second):
		t.Fatal("first-use native ch-go query never reached synthetic peer")
	}

	// Unauthorized viewer cannot cancel owner's running ClickHouse query.
	wOther := call(t, handler, "POST", "/api/v1/connections/"+conn.ID+"/db/cancel", `{"query_id":"ch-first-cancel-1"}`, otherToken, nil)
	if wOther.Code != 403 && wOther.Code != 404 {
		t.Fatalf("expected 403/404 for cross-user ClickHouse cancel, got %d: %s", wOther.Code, wOther.Body.String())
	}
	if killHits.Load() != 0 {
		t.Fatalf("cross-user cancel unexpectedly triggered KILL QUERY: %d", killHits.Load())
	}

	cancelRes := call(t, handler, "POST", "/api/v1/connections/"+conn.ID+"/db/cancel", `{"query_id":"ch-first-cancel-1"}`, rootToken, nil)
	status(t, cancelRes, 200)
	select {
	case code := <-done:
		if code == 200 {
			t.Fatalf("expected non-200 for canceled first-use ch-go query, got 200")
		}
	case <-time.After(4 * time.Second):
		t.Fatal("canceled first-use ch-go query did not exit")
	}
	if killHits.Load() < 1 {
		t.Fatalf("expected native KILL QUERY via ch-go control connection, got %d", killHits.Load())
	}
}

// TestIntegratedConnectorsClickHouseNativeCancelDropsConnectionAndCleanNextQuery proves
// mid-stream context cancellation drops the dirty ch-go socket and opens a clean fresh
// handshake returning exact [id, label] columns without stale wire data.
func TestIntegratedConnectorsClickHouseNativeCancelDropsConnectionAndCleanNextQuery(t *testing.T) {
	t.Parallel()
	const (
		expectedUser = "ch_cancel_user"
		expectedPass = "ch_cancel_pass"
		expectedDB   = "analytics"
	)

	var hellos atomic.Int32
	var holdNext atomic.Bool
	holdStarted := make(chan struct{})
	holdRelease := make(chan struct{})
	var startOnce, relOnce sync.Once
	release := func() { relOnce.Do(func() { close(holdRelease) }) }
	defer release()

	peer := testwire.Listen(t, func(conn net.Conn) {
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
		const rev = 54453
		r := proto.NewReader(conn)
		code, err := r.UVarInt()
		if err != nil || proto.ClientCode(code) != proto.ClientCodeHello {
			return
		}
		var hello proto.ClientHello
		if hello.Decode(r) != nil || hello.User != expectedUser || hello.Password != expectedPass {
			return
		}
		hellos.Add(1)
		var b proto.Buffer
		(&proto.ServerHello{Name: "ClickHouse", Major: 24, Minor: 8, Revision: rev, Timezone: "UTC"}).EncodeAware(&b, hello.ProtocolVersion)
		if _, err := conn.Write(b.Buf); err != nil {
			return
		}
		for {
			code, err := r.UVarInt()
			if err != nil || proto.ClientCode(code) == proto.ClientCodeCancel {
				return
			}
			if proto.ClientCode(code) != proto.ClientCodeQuery {
				return
			}
			q, ok := decodeChGoQueryAndEmptyData(r, rev)
			if !ok {
				return
			}

			var out []byte
			body := q.Body
			comp := q.Compression == proto.CompressionEnabled
			if strings.Contains(body, "SET session_timezone") || strings.Contains(body, "SET readonly=2") {
				var eof proto.Buffer
				proto.ServerCodeEndOfStream.Encode(&eof)
				_, _ = conn.Write(eof.Buf)
				continue
			}
			if strings.Contains(body, "getSetting('readonly')") {
				col := &proto.ColUInt8{}
				col.Append(2)
				_ = chGoAppendBlock(&out, comp, []proto.InputColumn{{Name: "mode", Data: col}}, 1)
				var eof proto.Buffer
				proto.ServerCodeEndOfStream.Encode(&eof)
				out = append(out, eof.Buf...)
				_, _ = conn.Write(out)
				continue
			}

			if holdNext.CompareAndSwap(true, false) {
				idCol := &proto.ColUInt64{}
				lblCol := &proto.ColStr{}
				idCol.Append(1)
				lblCol.Append("block-one")
				_ = chGoAppendBlock(&out, comp, []proto.InputColumn{{Name: "id", Data: idCol}, {Name: "label", Data: lblCol}}, 1)
				_, _ = conn.Write(out)
				startOnce.Do(func() { close(holdStarted) })
				<-holdRelease
				return
			}

			idCol := &proto.ColUInt64{}
			lblCol := &proto.ColStr{}
			idCol.Append(42)
			lblCol.Append("clean-after-cancel")
			_ = chGoAppendBlock(&out, comp, []proto.InputColumn{{Name: "id", Data: idCol}, {Name: "label", Data: lblCol}}, 1)
			var eof proto.Buffer
			proto.ServerCodeEndOfStream.Encode(&eof)
			out = append(out, eof.Buf...)
			_, _ = conn.Write(out)
		}
	})

	f := integrated(t, func(_ *state.Store, o *BootOptions) {
		o.Secrets = secrets.NewFileStore(t.TempDir())
		o.sqlWorkerStart = recordedClickHouseSQLWorker(t)
	})
	handler := f.app.handler
	ctx := context.Background()
	root, rootToken := seedAccount(t, f, "ch-cancel-root", true)
	ws, err := workspaces.New(f.store).Create(ctx, "CH Native Cancel Drop", t.TempDir(), root.ID)
	if err != nil {
		t.Fatal(err)
	}

	createBody := fmt.Sprintf(`{"name":"Saved CH Native Cancel Drop","kind":"clickhouse","params":{"host":"127.0.0.1","port":%d,"transport":"native","user":%q,"database":%q},"secret":%q,"read_only":true}`, peer.Port(), expectedUser, expectedDB, expectedPass)
	w := call(t, handler, "POST", "/api/v1/workspaces/"+ws.ID+"/connections", createBody, rootToken, nil)
	status(t, w, 200)
	var saved connectionsrepo.Connection
	if err := json.Unmarshal(w.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	queryPath := "/api/v1/connections/" + saved.ID + "/db/query"

	holdNext.Store(true)
	q1Ctx, q1Cancel := context.WithCancel(ctx)
	q1Done := make(chan int, 1)
	go func() {
		rec := call(t, handler, "POST", queryPath, `{"statement":"SELECT fixture","node":"db:analytics","read_only":true}`, rootToken, func(r *http.Request) {
			*r = *r.WithContext(q1Ctx)
		})
		q1Done <- rec.Code
	}()
	select {
	case <-holdStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for ClickHouse native block #1 before cancel")
	}
	q1Cancel()
	release()
	if code1 := <-q1Done; code1 == 200 {
		t.Fatalf("cancelled ClickHouse native query unexpectedly succeeded with 200")
	}
	hellosAfterCancel := hellos.Load()

	w2 := call(t, handler, "POST", queryPath, `{"statement":"SELECT fixture","node":"db:analytics","read_only":true}`, rootToken, nil)
	status(t, w2, 200)
	if hellos.Load() <= hellosAfterCancel {
		t.Fatalf("expected clean fresh ch-go handshake after cancel/drop: before=%d after=%d", hellosAfterCancel, hellos.Load())
	}
	var res struct {
		Columns []struct {
			Name string `json:"name"`
		} `json:"columns"`
		Rows [][]any `json:"rows"`
	}
	if err := json.Unmarshal(w2.Body.Bytes(), &res); err != nil {
		t.Fatal(err, w2.Body.String())
	}
	if len(res.Columns) != 2 || res.Columns[0].Name != "id" || res.Columns[1].Name != "label" || len(res.Rows) != 1 || res.Rows[0][1] != "clean-after-cancel" {
		t.Fatalf("unexpected clean post-cancel output: %s", w2.Body.String())
	}
}

// TestIntegratedConnectorsMongoNativeCancelKillOpAndScopedDenial proves mounted
// MongoDB query cancellation via POST /db/cancel drives $currentOp -> killOp with
// the server-owned otto: comment tag, blocks cross-user cancel attempts, and keeps
// the saved connection clean for a subsequent read.
func TestIntegratedConnectorsMongoNativeCancelKillOpAndScopedDenial(t *testing.T) {
	t.Parallel()
	var holdNextFind atomic.Bool
	var currentOpHits, killOpHits atomic.Int32
	heldStarted := make(chan struct{})
	killSeen := make(chan struct{})
	var startOnce, killOnce sync.Once
	var mu sync.Mutex
	var capturedComment string

	server := testwire.Listen(t, func(conn net.Conn) {
		defer conn.Close()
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
			if opcode == 2013 && body[4] == 0 {
				raw = body[5:]
			} else if opcode == 2004 {
				i := 4
				for i < len(body) && body[i] != 0 {
					i++
				}
				if i+9 > len(body) {
					return
				}
				raw = body[i+9:]
			} else {
				return
			}
			docSize := int(binary.LittleEndian.Uint32(raw))
			var cmd bson.D
			if bson.Unmarshal(raw[:docSize], &cmd) != nil || len(cmd) == 0 {
				return
			}
			reply := bson.D{{Key: "ok", Value: float64(1)}}
			switch cmd[0].Key {
			case "isMaster", "ismaster", "hello":
				reply = append(reply,
					bson.E{Key: "isWritablePrimary", Value: true},
					bson.E{Key: "helloOk", Value: true},
					bson.E{Key: "minWireVersion", Value: int32(0)},
					bson.E{Key: "maxWireVersion", Value: int32(25)},
					bson.E{Key: "maxBsonObjectSize", Value: int32(16777216)},
					bson.E{Key: "maxMessageSizeBytes", Value: int32(48000000)},
					bson.E{Key: "maxWriteBatchSize", Value: int32(100000)},
				)
			case "aggregate":
				currentOpHits.Add(1)
				reply = append(reply, bson.E{Key: "cursor", Value: bson.D{
					{Key: "id", Value: int64(0)},
					{Key: "ns", Value: "admin.$cmd.aggregate"},
					{Key: "firstBatch", Value: bson.A{bson.D{{Key: "opid", Value: "shard01:9001"}}}},
				}})
			case "killOp":
				killOpHits.Add(1)
				killOnce.Do(func() { close(killSeen) })
			case "find":
				for _, elem := range cmd {
					if elem.Key == "comment" {
						if s, ok := elem.Value.(string); ok {
							mu.Lock()
							capturedComment = s
							mu.Unlock()
						}
					}
				}
				if holdNextFind.CompareAndSwap(true, false) {
					startOnce.Do(func() { close(heldStarted) })
					select {
					case <-killSeen:
					case <-time.After(4 * time.Second):
					}
					reply = bson.D{
						{Key: "ok", Value: float64(0)},
						{Key: "code", Value: int32(11601)},
						{Key: "codeName", Value: "Interrupted"},
						{Key: "errmsg", Value: "operation was interrupted"},
					}
				} else {
					reply = append(reply, bson.E{Key: "cursor", Value: bson.D{
						{Key: "id", Value: int64(0)},
						{Key: "ns", Value: "shop.orders"},
						{Key: "firstBatch", Value: bson.A{bson.D{{Key: "_id", Value: int32(7)}, {Key: "status", Value: "clean-after-killop"}}}},
					}})
				}
			}
			encoded, err := bson.Marshal(reply)
			if err != nil {
				return
			}
			var resp []byte
			if opcode == 2004 {
				resp = make([]byte, 36)
				binary.LittleEndian.PutUint32(resp[12:], 1)
				binary.LittleEndian.PutUint32(resp[32:], 1)
			} else {
				resp = make([]byte, 21)
				binary.LittleEndian.PutUint32(resp[12:], 2013)
			}
			resp = append(resp, encoded...)
			binary.LittleEndian.PutUint32(resp, uint32(len(resp)))
			binary.LittleEndian.PutUint32(resp[8:], binary.LittleEndian.Uint32(header[4:]))
			if _, err := conn.Write(resp); err != nil {
				return
			}
		}
	})

	f := integrated(t, func(_ *state.Store, o *BootOptions) {
		o.Secrets = secrets.NewFileStore(t.TempDir())
	})
	handler := f.app.handler
	ctx := context.Background()

	root, rootToken := seedAccount(t, f, "mongo278-cancel-root", true)
	other, otherToken := seedAccount(t, f, "mongo278-cancel-other", false)
	ws, err := workspaces.New(f.store).Create(ctx, "Mongo Native Cancel", t.TempDir(), root.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := workspaces.New(f.store).SetMember(ctx, ws.ID, other.ID, workspaces.Viewer); err != nil {
		t.Fatal(err)
	}

	createBody := fmt.Sprintf(`{"name":"Saved Mongo Cancel","kind":"mongodb","params":{"conn_string":"mongodb://127.0.0.1:%d/shop"},"read_only":true}`, server.Port())
	cr := call(t, handler, "POST", "/api/v1/workspaces/"+ws.ID+"/connections", createBody, rootToken, nil)
	status(t, cr, 200)
	var saved connectionsrepo.Connection
	if err := json.Unmarshal(cr.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}

	holdNextFind.Store(true)
	queryDone := make(chan int, 1)
	go func() {
		bodyBytes, _ := json.Marshal(map[string]any{
			"statement": `{"collection":"orders","op":"find","filter":{"status":"open"}}`,
			"query_id":  "mongo-cancel-1",
			"node":      "db:shop",
			"max_rows":  10,
			"read_only": true,
		})
		res := call(t, handler, "POST", "/api/v1/connections/"+saved.ID+"/db/query", string(bodyBytes), rootToken, nil)
		queryDone <- res.Code
	}()
	select {
	case <-heldStarted:
	case <-time.After(4 * time.Second):
		t.Fatal("held MongoDB find never reached synthetic wire")
	}

	// Cross-user cancel attempt must be denied before reaching MongoDB wire.
	wOther := call(t, handler, "POST", "/api/v1/connections/"+saved.ID+"/db/cancel", `{"query_id":"mongo-cancel-1"}`, otherToken, nil)
	if wOther.Code != 403 && wOther.Code != 404 {
		t.Fatalf("expected 403/404 for cross-user Mongo cancel, got %d: %s", wOther.Code, wOther.Body.String())
	}
	if killOpHits.Load() != 0 {
		t.Fatalf("cross-user cancel unexpectedly sent killOp: %d", killOpHits.Load())
	}

	// Owner cancel triggers $currentOp -> killOp and aborts the held find.
	wCancel := call(t, handler, "POST", "/api/v1/connections/"+saved.ID+"/db/cancel", `{"query_id":"mongo-cancel-1"}`, rootToken, nil)
	status(t, wCancel, 200)
	select {
	case code := <-queryDone:
		if code == 200 {
			t.Fatalf("expected non-200 for canceled MongoDB find, got 200")
		}
	case <-time.After(4 * time.Second):
		t.Fatal("canceled MongoDB find did not exit")
	}
	if currentOpHits.Load() < 1 || killOpHits.Load() < 1 {
		t.Fatalf("expected $currentOp and killOp on wire; currentOp=%d killOp=%d", currentOpHits.Load(), killOpHits.Load())
	}
	mu.Lock()
	comment := capturedComment
	mu.Unlock()
	if !strings.HasPrefix(comment, "otto:") {
		t.Fatalf("expected server-owned otto: comment tag on find, got %q", comment)
	}

	// Follow-up ordinary find succeeds cleanly on the same saved connection.
	nextBytes, _ := json.Marshal(map[string]any{
		"statement": `{"collection":"orders","op":"find","filter":{}}`,
		"node":      "db:shop",
		"max_rows":  10,
		"read_only": true,
	})
	wNext := call(t, handler, "POST", "/api/v1/connections/"+saved.ID+"/db/query", string(nextBytes), rootToken, nil)
	status(t, wNext, 200)
	if !strings.Contains(wNext.Body.String(), "clean-after-killop") {
		t.Fatalf("unexpected post-cancel MongoDB find response: %s", wNext.Body.String())
	}
}

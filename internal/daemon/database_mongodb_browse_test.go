package daemon

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"go.mongodb.org/mongo-driver/v2/bson"
	"otto/internal/access"
	"otto/internal/connectionsrepo"
	"otto/internal/dbdrivers/testwire"
	"otto/internal/secrets"
	"otto/internal/state"
	"otto/internal/workspaces"
)

type syntheticMongoPeer struct {
	server        *testwire.Server
	connections   atomic.Int32
	listDBHits    atomic.Int32
	listCollHits  atomic.Int32
	findPage1Hits atomic.Int32
	findPage2Hits atomic.Int32
	writeHits     atomic.Int32
	mu            sync.Mutex
	findColls     []string
}

func startSyntheticMongoPeer(t *testing.T, bidiColl, secondColl string) *syntheticMongoPeer {
	t.Helper()
	p := &syntheticMongoPeer{}
	p.server = testwire.Listen(t, func(c net.Conn) {
		p.connections.Add(1)
		p.serve(c, bidiColl, secondColl)
	})
	return p
}

func bsonField(doc bson.D, key string) (any, bool) {
	for _, e := range doc {
		if e.Key == key {
			return e.Value, true
		}
	}
	return nil, false
}

func (p *syntheticMongoPeer) serve(conn net.Conn, bidiColl, secondColl string) {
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
		if len(raw) < 4 {
			return
		}
		docSize := int(binary.LittleEndian.Uint32(raw))
		if docSize < 5 || docSize > len(raw) {
			return
		}
		var cmd bson.D
		if bson.Unmarshal(raw[:docSize], &cmd) != nil || len(cmd) == 0 {
			return
		}
		name := cmd[0].Key
		reply := bson.D{{Key: "ok", Value: float64(1)}}
		switch name {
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
		case "buildInfo":
			reply = append(reply, bson.E{Key: "version", Value: "8.0.4-otto-fixture"})
		case "listDatabases":
			p.listDBHits.Add(1)
			reply = append(reply, bson.E{Key: "databases", Value: bson.A{bson.D{{Key: "name", Value: "shop"}}}})
		case "listCollections":
			p.listCollHits.Add(1)
			batch := bson.A{
				bson.D{{Key: "name", Value: bidiColl}, {Key: "type", Value: "collection"}},
				bson.D{{Key: "name", Value: secondColl}, {Key: "type", Value: "collection"}},
			}
			reply = append(reply, bson.E{Key: "cursor", Value: bson.D{{Key: "id", Value: int64(0)}, {Key: "ns", Value: "shop.$cmd.listCollections"}, {Key: "firstBatch", Value: batch}}})
		case "find":
			coll, _ := cmd[0].Value.(string)
			p.mu.Lock()
			p.findColls = append(p.findColls, coll)
			p.mu.Unlock()
			filterDoc, _ := bsonField(cmd, "filter")
			filterRaw, _ := bson.MarshalExtJSON(filterDoc, false, false)
			filterText := string(filterRaw)
			var batch bson.A
			if strings.Contains(filterText, `"$gt"`) {
				p.findPage2Hits.Add(1)
				batch = bson.A{
					bson.D{{Key: "_id", Value: int32(3)}, {Key: "status", Value: "open"}, {Key: "label", Value: "שלום-gamma"}},
				}
			} else {
				p.findPage1Hits.Add(1)
				batch = bson.A{
					bson.D{{Key: "_id", Value: int32(1)}, {Key: "status", Value: "open"}, {Key: "label", Value: "alpha"}},
					bson.D{{Key: "_id", Value: int32(2)}, {Key: "status", Value: "open"}, {Key: "label", Value: "beta"}},
					bson.D{{Key: "_id", Value: int32(3)}, {Key: "status", Value: "open"}, {Key: "label", Value: "שלום-gamma"}},
				}
			}
			reply = append(reply, bson.E{Key: "cursor", Value: bson.D{{Key: "id", Value: int64(0)}, {Key: "ns", Value: "shop." + coll}, {Key: "firstBatch", Value: batch}}})
		case "insert", "update", "delete":
			p.writeHits.Add(1)
			reply = bson.D{{Key: "ok", Value: float64(0)}, {Key: "code", Value: int32(13)}, {Key: "errmsg", Value: "fixture read-only"}}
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
}

func TestIntegratedConnectorsSavedMongoBrowseFindAndCursorPagingProof(t *testing.T) {
	t.Parallel()
	const bidiColl = "orders_הזמנות"
	const secondColl = "events_אירועים"

	peer := startSyntheticMongoPeer(t, bidiColl, secondColl)

	f := integrated(t, func(_ *state.Store, o *BootOptions) {
		o.Secrets = secrets.NewFileStore(t.TempDir())
	})
	handler := f.app.handler
	ctx := context.Background()

	root, rootToken := seedAccount(t, f, "mongo-root", true)
	viewer, viewerToken := seedAccount(t, f, "mongo-viewer", false)
	if err := access.NewGrantsRepo(f.store).SetGrants(ctx, viewer.ID, []access.Grant{{Feature: access.Database, Capability: access.View}}); err != nil {
		t.Fatal(err)
	}
	ws, err := workspaces.New(f.store).Create(ctx, "Connectors Mongo Browse", t.TempDir(), root.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := workspaces.New(f.store).SetMember(ctx, ws.ID, viewer.ID, workspaces.Viewer); err != nil {
		t.Fatal(err)
	}

	// Create saved MongoDB connection with read_only=true and Enforced default policy.
	createBody := fmt.Sprintf(`{"name":"Saved Mongo ReadOnly","kind":"mongodb","params":{"conn_string":"mongodb://127.0.0.1:%d/shop"},"read_only":true}`, peer.server.Port())
	w := call(t, handler, "POST", "/api/v1/workspaces/"+ws.ID+"/connections", createBody, rootToken, nil)
	status(t, w, 200)
	var saved connectionsrepo.Connection
	if err := json.Unmarshal(w.Body.Bytes(), &saved); err != nil {
		t.Fatal(err, w.Body.String())
	}
	if saved.ID == "" || !saved.ReadOnly {
		t.Fatalf("unexpected saved mongo connection: %+v", saved)
	}
	pol, err := access.NewResourceAccessRepo(f.store).GetPolicy(ctx, access.Connection, saved.ID)
	if err != nil || pol.Mode != access.Enforced {
		t.Fatalf("new saved mongo connection must default to enforced policy: %+v err=%v", pol, err)
	}

	base := "/api/v1/connections/" + saved.ID + "/db/"

	// Auth denials reach zero MongoDB wire connections.
	status(t, call(t, handler, "GET", base+"schema", "", "", nil), 401)
	status(t, call(t, handler, "GET", base+"schema", "", viewerToken, nil), 404)
	if peer.connections.Load() != 0 {
		t.Fatalf("unauthorized callers dialed MongoDB peer: %d", peer.connections.Load())
	}

	// Browse databases and mixed-direction collections.
	w = call(t, handler, "GET", base+"schema", "", rootToken, nil)
	status(t, w, 200)
	if !strings.Contains(w.Body.String(), `"db:shop"`) {
		t.Fatalf("mongo schema root missing shop db: %s", w.Body.String())
	}

	w = call(t, handler, "POST", base+"schema/children", `{"path":"db:shop"}`, rootToken, nil)
	status(t, w, 200)
	var nodes []struct {
		ID    string `json:"id"`
		Label string `json:"label"`
		Kind  string `json:"kind"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &nodes); err != nil {
		t.Fatal(err, w.Body.String())
	}
	foundBidi := false
	for _, n := range nodes {
		if n.Label == bidiColl && n.ID == "db:shop/coll:"+bidiColl {
			foundBidi = true
		}
	}
	if !foundBidi || len(nodes) != 2 {
		t.Fatalf("mixed-direction MongoDB collection label lost: %+v raw=%s", nodes, w.Body.String())
	}

	// Filtered find on mixed-direction collection returns page 1 with next_cursor.
	findStmt := fmt.Sprintf(`{"collection":%q,"op":"find","filter":{"status":"open"}}`, bidiColl)
	page1Req, _ := json.Marshal(map[string]any{"statement": findStmt, "node": "db:shop", "max_rows": 2, "read_only": true})
	w = call(t, handler, "POST", base+"query", string(page1Req), rootToken, nil)
	status(t, w, 200)
	var page1 struct {
		Rows        [][]any `json:"rows"`
		Truncated   bool    `json:"truncated"`
		AutoLimited *uint64 `json:"auto_limited"`
		NextCursor  any     `json:"next_cursor"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &page1); err != nil {
		t.Fatal(err, w.Body.String())
	}
	if len(page1.Rows) != 2 || !page1.Truncated || page1.AutoLimited == nil || *page1.AutoLimited != 2 || page1.NextCursor == nil {
		t.Fatalf("unexpected mongo page 1 result: %+v raw=%s", page1, w.Body.String())
	}

	// Page 2 with cursor continues keyset paging ($gt on _id) and retains mixed-direction label.
	page2Req, _ := json.Marshal(map[string]any{"statement": findStmt, "node": "db:shop", "max_rows": 2, "cursor": page1.NextCursor, "read_only": true})
	w = call(t, handler, "POST", base+"query", string(page2Req), rootToken, nil)
	status(t, w, 200)
	var page2 struct {
		Rows       [][]any `json:"rows"`
		Truncated  bool    `json:"truncated"`
		NextCursor any     `json:"next_cursor"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &page2); err != nil {
		t.Fatal(err, w.Body.String())
	}
	if len(page2.Rows) != 1 || page2.Truncated || page2.NextCursor != nil || !strings.Contains(w.Body.String(), "שלום-gamma") {
		t.Fatalf("unexpected mongo page 2 result: %+v raw=%s", page2, w.Body.String())
	}
	if peer.findPage1Hits.Load() != 1 || peer.findPage2Hits.Load() != 1 || peer.writeHits.Load() != 0 {
		t.Fatalf("unexpected mongo wire counts: p1=%d p2=%d writes=%d", peer.findPage1Hits.Load(), peer.findPage2Hits.Load(), peer.writeHits.Load())
	}

	// Read-only refusal blocks insertOne before touching wire.
	writeStmt := fmt.Sprintf(`{"collection":%q,"op":"insertOne","document":{"x":1}}`, bidiColl)
	writeReq, _ := json.Marshal(map[string]any{"statement": writeStmt, "node": "db:shop", "read_only": true})
	w = call(t, handler, "POST", base+"query", string(writeReq), rootToken, nil)
	status(t, w, 403)
	if !strings.Contains(w.Body.String(), "read_only:") || peer.writeHits.Load() != 0 {
		t.Fatalf("expected read_only refusal with 0 writes: code=%d body=%s writes=%d", w.Code, w.Body.String(), peer.writeHits.Load())
	}

	// Merged history preserves mixed-direction collection find for owner and hides from viewer.
	w = call(t, handler, "GET", "/api/v1/db/history?connection_id="+url.QueryEscape(saved.ID), "", rootToken, nil)
	status(t, w, 200)
	if !strings.Contains(w.Body.String(), bidiColl) {
		t.Fatalf("merged history lost mixed-direction collection name: %s", w.Body.String())
	}
	w = call(t, handler, "GET", "/api/v1/db/history?connection_id="+url.QueryEscape(saved.ID), "", viewerToken, nil)
	status(t, w, 200)
	if strings.Contains(w.Body.String(), bidiColl) || !strings.Contains(w.Body.String(), `"skipped":1`) {
		t.Fatalf("unauthorized viewer leaked mongo history: %s", w.Body.String())
	}
}

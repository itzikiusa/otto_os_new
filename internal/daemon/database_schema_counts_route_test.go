package daemon

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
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

type syntheticMongoCountsPeer struct {
	server    *testwire.Server
	dials     atomic.Int32
	countHits atomic.Int32
}

func startSyntheticMongoCountsPeer(t *testing.T) *syntheticMongoCountsPeer {
	t.Helper()
	p := &syntheticMongoCountsPeer{}
	p.server = testwire.Listen(t, func(conn net.Conn) {
		p.dials.Add(1)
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
			case "listCollections":
				batch := bson.A{
					bson.D{{Key: "name", Value: "orders"}, {Key: "type", Value: "collection"}},
					bson.D{{Key: "name", Value: "events"}, {Key: "type", Value: "collection"}},
				}
				reply = append(reply, bson.E{Key: "cursor", Value: bson.D{
					{Key: "id", Value: int64(0)},
					{Key: "ns", Value: "shop.$cmd.listCollections"},
					{Key: "firstBatch", Value: batch},
				}})
			case "count":
				p.countHits.Add(1)
				coll, _ := cmd[0].Value.(string)
				n := int64(42)
				if coll == "orders" {
					n = 1234
				}
				reply = append(reply, bson.E{Key: "n", Value: n})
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
	return p
}

func TestIntegratedConnectorsMountedSchemaCountsRouteParity(t *testing.T) {
	t.Parallel()
	peer := startSyntheticMongoCountsPeer(t)

	f := integrated(t, func(_ *state.Store, o *BootOptions) {
		o.Secrets = secrets.NewFileStore(t.TempDir())
	})
	handler := f.app.handler
	ctx := context.Background()

	root, rootToken := seedAccount(t, f, "counts-root", true)
	viewer, viewerToken := seedAccount(t, f, "counts-viewer", false)
	if err := access.NewGrantsRepo(f.store).SetGrants(ctx, viewer.ID, []access.Grant{{Feature: access.Database, Capability: access.View}}); err != nil {
		t.Fatal(err)
	}
	ws, err := workspaces.New(f.store).Create(ctx, "Connectors Schema Counts", t.TempDir(), root.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := workspaces.New(f.store).SetMember(ctx, ws.ID, viewer.ID, workspaces.Viewer); err != nil {
		t.Fatal(err)
	}

	createBody := fmt.Sprintf(`{"name":"Saved Mongo Counts","kind":"mongodb","params":{"conn_string":"mongodb://127.0.0.1:%d/shop"},"read_only":true}`, peer.server.Port())
	w := call(t, handler, "POST", "/api/v1/workspaces/"+ws.ID+"/connections", createBody, rootToken, nil)
	status(t, w, 200)
	var saved connectionsrepo.Connection
	if err := json.Unmarshal(w.Body.Bytes(), &saved); err != nil {
		t.Fatal(err, w.Body.String())
	}

	countsPath := "/api/v1/connections/" + saved.ID + "/db/schema/counts"

	// 1. Auth denials reach zero DB wire dials (matches Rust schema_counts WorkspaceRole::Viewer gate).
	status(t, call(t, handler, "POST", countsPath, `{"path":"db:shop","labels":["orders"]}`, "", nil), 401)
	status(t, call(t, handler, "POST", countsPath, `{"path":"db:shop","labels":["orders"]}`, viewerToken, nil), 404)
	if peer.dials.Load() != 0 {
		t.Fatalf("unauthorized schema/counts dialed Mongo peer: %d", peer.dials.Load())
	}

	// 2. Empty labels short-circuits with {"counts":[]} and zero DB wire dials (matches Rust service.rs:1988).
	wEmpty := call(t, handler, "POST", countsPath, `{"path":"db:shop","labels":[]}`, rootToken, nil)
	status(t, wEmpty, 200)
	if wEmpty.Body.String() != `{"counts":[]}` {
		t.Fatalf("expected empty counts array, got %s", wEmpty.Body.String())
	}
	if peer.dials.Load() != 0 {
		t.Fatalf("empty labels should not dial peer, got dials=%d", peer.dials.Load())
	}

	// 3. Requested label filter returns exact compact count badge matching UI SchemaTree.svelte contract.
	wOne := call(t, handler, "POST", countsPath, `{"path":"db:shop","labels":["orders"]}`, rootToken, nil)
	status(t, wOne, 200)
	var oneResp struct {
		Counts []struct {
			Label  string `json:"label"`
			Detail string `json:"detail"`
		} `json:"counts"`
	}
	if err := json.Unmarshal(wOne.Body.Bytes(), &oneResp); err != nil {
		t.Fatal(err, wOne.Body.String())
	}
	if len(oneResp.Counts) != 1 || oneResp.Counts[0].Label != "orders" || oneResp.Counts[0].Detail != "1.2K" {
		t.Fatalf("unexpected single-label counts payload: %s", wOne.Body.String())
	}

	// 4. Multi-label request returns both badges (orders=1.2K, events=42) with non-zero count wire hits.
	wBoth := call(t, handler, "POST", countsPath, `{"path":"db:shop","labels":["orders","events"]}`, rootToken, nil)
	status(t, wBoth, 200)
	var bothResp struct {
		Counts []struct {
			Label  string `json:"label"`
			Detail string `json:"detail"`
		} `json:"counts"`
	}
	if err := json.Unmarshal(wBoth.Body.Bytes(), &bothResp); err != nil {
		t.Fatal(err, wBoth.Body.String())
	}
	got := map[string]string{}
	for _, entry := range bothResp.Counts {
		got[entry.Label] = entry.Detail
	}
	if len(got) != 2 || got["orders"] != "1.2K" || got["events"] != "42" {
		t.Fatalf("unexpected multi-label counts payload: %s", wBoth.Body.String())
	}
	if peer.countHits.Load() == 0 {
		t.Fatalf("expected synthetic Mongo peer count commands to be exercised")
	}
}

package daemon

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"github.com/twmb/franz-go/pkg/kmsg"
	"hash/crc32"
	"io"
	"net"
	"otto/internal/brokers"
	"otto/internal/workflows"
	"otto/internal/workspaces"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

var mountedWorkflowKafkaTopicID = [16]byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16}

// Narrow test-only reuse of internal/brokers/kafka_peer_test.go (frozen helper).
// Real length/correlation/header/body encoding over private loopback sockets.
// The peer contains no adapter decisions, retry/pool logic, or canned feature
// DTOs: callbacks inspect actual upstream request structures.
type mountedWorkflowKafkaPeer struct {
	t           *testing.T
	listener    net.Listener
	mu          sync.Mutex
	connections map[net.Conn]bool
	requests    []kmsg.Request
	apiMax      map[int16]int16
	wg          sync.WaitGroup
	accepted    atomic.Int64
	handler     func(kmsg.Request) (kmsg.Response, error)
}

func newMountedWorkflowKafkaPeer(t *testing.T, handler func(kmsg.Request) (kmsg.Response, error)) *mountedWorkflowKafkaPeer {
	t.Helper()
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	return newMountedWorkflowKafkaPeerListener(t, l, handler)
}
func newMountedWorkflowKafkaPeerListener(t *testing.T, l net.Listener, handler func(kmsg.Request) (kmsg.Response, error)) *mountedWorkflowKafkaPeer {
	p := &mountedWorkflowKafkaPeer{t: t, listener: l, connections: map[net.Conn]bool{}, handler: handler}
	p.wg.Add(1)
	go func() {
		defer p.wg.Done()
		for {
			c, e := l.Accept()
			if e != nil {
				return
			}
			p.accepted.Add(1)
			p.mu.Lock()
			p.connections[c] = true
			p.mu.Unlock()
			p.wg.Add(1)
			go p.serve(c)
		}
	}()
	t.Cleanup(p.Close)
	return p
}
func (p *mountedWorkflowKafkaPeer) Close() {
	p.listener.Close()
	p.mu.Lock()
	for c := range p.connections {
		c.Close()
	}
	p.mu.Unlock()
	p.wg.Wait()
}
func (p *mountedWorkflowKafkaPeer) Address() string { return p.listener.Addr().String() }
func (p *mountedWorkflowKafkaPeer) serve(c net.Conn) {
	defer p.wg.Done()
	defer func() { c.Close(); p.mu.Lock(); delete(p.connections, c); p.mu.Unlock() }()
	for {
		var h [4]byte
		if _, e := io.ReadFull(c, h[:]); e != nil {
			return
		}
		size := binary.BigEndian.Uint32(h[:])
		if size < 10 || size > 8<<20 {
			p.t.Error("invalid private request size", size)
			return
		}
		b := make([]byte, size)
		if _, e := io.ReadFull(c, b); e != nil {
			return
		}
		key := int16(binary.BigEndian.Uint16(b))
		version := int16(binary.BigEndian.Uint16(b[2:]))
		correlation := binary.BigEndian.Uint32(b[4:])
		clientLen := int(int16(binary.BigEndian.Uint16(b[8:])))
		at := 10
		if clientLen >= 0 {
			if at+clientLen > len(b) {
				p.t.Error("bad client ID")
				return
			}
			if string(b[at:at+clientLen]) != "otto-brokers" {
				p.t.Error("client ID changed")
			}
			at += clientLen
		}
		req := kmsg.RequestForKey(key)
		if req == nil {
			p.t.Error("unknown API", key)
			return
		}
		req.SetVersion(version)
		if req.IsFlexible() {
			if at >= len(b) || b[at] != 0 {
				p.t.Error("unexpected request header tags")
				return
			}
			at++
		}
		if e := req.ReadFrom(b[at:]); e != nil {
			p.t.Error(e)
			return
		}
		p.mu.Lock()
		p.requests = append(p.requests, req)
		p.mu.Unlock()
		var response kmsg.Response
		var e error
		if key == 18 {
			r := kmsg.NewPtrApiVersionsResponse()
			for _, v := range [][2]int16{{18, 3}, {3, 8}, {0, 7}, {2, 4}, {19, 3}, {20, 3}, {32, 2}, {33, 1}, {16, 3}, {15, 4}, {9, 5}, {8, 6}, {10, 2}, {17, 1}, {36, 1}, {1, 11}} {
				p.mu.Lock()
				maximum, override := p.apiMax[v[0]]
				p.mu.Unlock()
				if override {
					v[1] = maximum
				}
				r.ApiKeys = append(r.ApiKeys, kmsg.ApiVersionsResponseApiKey{ApiKey: v[0], MaxVersion: v[1]})
			}
			response = r
		} else if p.handler != nil {
			response, e = p.handler(req)
		} else if key == 3 {
			response = p.metadata()
		} else {
			e = fmt.Errorf("unexpected peer API %d", key)
		}
		if e != nil {
			p.t.Error(e)
			return
		}
		if response == nil {
			p.t.Error("missing response")
			return
		}
		response.SetVersion(version)
		out := make([]byte, 4)
		out = binary.BigEndian.AppendUint32(out, correlation)
		if response.IsFlexible() && key != 18 {
			out = append(out, 0)
		}
		out = response.AppendTo(out)
		binary.BigEndian.PutUint32(out, uint32(len(out)-4))
		if _, e = c.Write(out); e != nil {
			return
		}
	}
}
func (p *mountedWorkflowKafkaPeer) metadata() *kmsg.MetadataResponse {
	r := kmsg.NewPtrMetadataResponse()
	a := p.listener.Addr().(*net.TCPAddr)
	r.Brokers = []kmsg.MetadataResponseBroker{{NodeID: 1, Host: "127.0.0.1", Port: int32(a.Port)}}
	r.ControllerID = 1
	cluster := "fixture-cluster"
	r.ClusterID = &cluster
	topic := "fixture"
	r.Topics = []kmsg.MetadataResponseTopic{{Topic: &topic, TopicID: mountedWorkflowKafkaTopicID, Partitions: []kmsg.MetadataResponseTopicPartition{{Partition: 0, Leader: 1, Replicas: []int32{1}, ISR: []int32{1}}}}}
	return r
}
func (p *mountedWorkflowKafkaPeer) count(key int16) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for _, r := range p.requests {
		if r.Key() == key {
			n++
		}
	}
	return n
}

func mountedWorkflowKafkaBatch(first, last int64, records []kmsg.Record) []byte {
	var bytes []byte
	for _, r := range records {
		// A captured record may already have a multi-byte length varint. Start
		// from the one-byte zero prefix before measuring only its body again.
		r.Length = 0
		wire := r.AppendTo(nil)
		r.Length = int32(len(wire) - 1)
		bytes = r.AppendTo(bytes)
	}
	b := kmsg.RecordBatch{FirstOffset: first, PartitionLeaderEpoch: 0, Magic: 2, LastOffsetDelta: int32(last - first), FirstTimestamp: 1700000000000, MaxTimestamp: 1700000000000, ProducerID: -1, ProducerEpoch: -1, FirstSequence: -1, NumRecords: int32(len(records)), Records: bytes}
	b.Length = int32(49 + len(bytes))
	wire := b.AppendTo(nil)
	b.CRC = int32(crc32.Checksum(wire[21:], crc32.MakeTable(crc32.Castagnoli)))
	return b.AppendTo(nil)
}
func mountedWorkflowKafkaConsumePeer(t *testing.T, batch []byte, high int64, beforeFetch func(), pause ...time.Duration) *mountedWorkflowKafkaPeer {
	var peer *mountedWorkflowKafkaPeer
	peer = newMountedWorkflowKafkaPeer(t, func(req kmsg.Request) (kmsg.Response, error) {
		switch r := req.(type) {
		case *kmsg.MetadataRequest:
			return peer.metadata(), nil
		case *kmsg.ListOffsetsRequest:
			out := kmsg.NewPtrListOffsetsResponse()
			for _, topic := range r.Topics {
				target := kmsg.ListOffsetsResponseTopic{Topic: topic.Topic}
				for _, p := range topic.Partitions {
					offset := high
					if p.Timestamp == -2 {
						offset = 0
					}
					target.Partitions = append(target.Partitions, kmsg.ListOffsetsResponseTopicPartition{Partition: p.Partition, Offset: offset})
				}
				out.Topics = append(out.Topics, target)
			}
			return out, nil
		case *kmsg.FetchRequest:
			if r.Version >= 13 && r.Topics[0].TopicID != mountedWorkflowKafkaTopicID {
				return nil, fmt.Errorf("fetch topic ID differs")
			}
			if beforeFetch != nil {
				beforeFetch()
			}
			if len(pause) > 0 {
				time.Sleep(pause[0])
			}
			if r.ReplicaID != -1 || r.MaxBytes != 8*1024*1024 || r.MaxWaitMillis != 500 || r.IsolationLevel != 0 || len(r.Topics) != 1 {
				return nil, fmt.Errorf("source fetch settings differ")
			}
			for _, p := range r.Topics[0].Partitions {
				if p.PartitionMaxBytes != 1024*1024 {
					return nil, fmt.Errorf("per-partition fetch bound differs")
				}
			}
			out := kmsg.NewPtrFetchResponse()
			out.Topics = []kmsg.FetchResponseTopic{{Topic: "fixture", TopicID: mountedWorkflowKafkaTopicID, Partitions: []kmsg.FetchResponseTopicPartition{{Partition: 0, HighWatermark: high, LogStartOffset: 0, LastStableOffset: high, RecordBatches: batch}}}}
			return out, nil
		}
		return nil, fmt.Errorf("unexpected consume API %d", req.Key())
	})
	return peer
}

func TestWorkflowBrokerPeekMountedHTTPActualEncodedPeer(t *testing.T) {
	batch := mountedWorkflowKafkaBatch(0, 0, []kmsg.Record{{Key: []byte("private-key"), Value: []byte(`{"answer":42}`)}})
	peer := mountedWorkflowKafkaConsumePeer(t, batch, 1, nil)
	f := integrated(t, nil)
	owner, token := seedAccount(t, f, "mounted-workflow-broker", true)
	ws, e := workspaces.New(f.store).Create(context.Background(), "Mounted broker", t.TempDir(), owner.ID)
	if e != nil {
		t.Fatal(e)
	}
	request, _ := json.Marshal(brokers.UpsertClusterReq{Name: "private actual wire peer", BootstrapServers: peer.Address(), SecurityProtocol: brokers.Plaintext})
	created := call(t, f.app.handler, "POST", "/api/v1/workspaces/"+ws.ID+"/brokers/clusters", string(request), token, nil)
	status(t, created, 201)
	var cluster brokers.BrokerCluster
	if e := json.Unmarshal(created.Body.Bytes(), &cluster); e != nil {
		t.Fatal(e, created.Body.String())
	}
	params, _ := json.Marshal(map[string]any{"cluster_id": cluster.ID, "topic": "fixture"})
	graph := workflows.Graph{Nodes: []workflows.Node{{ID: "peek", Kind: "broker_peek", Params: params}}}
	body, _ := json.Marshal(map[string]any{"name": "Mounted broker peek", "graph": graph})
	wf := mountedWorkflowDecode[workflows.Workflow](t, call(t, f.app.handler, "POST", "/api/v1/workspaces/"+ws.ID+"/workflows", string(body), token, nil))
	admitted := mountedWorkflowDecode[workflows.WorkflowRun](t, call(t, f.app.handler, "POST", "/api/v1/workflows/"+wf.ID+"/run", `{}`, token, nil))
	deadline := time.Now().Add(10 * time.Second)
	var got workflows.WorkflowRun
	for {
		got = mountedWorkflowDecode[workflows.WorkflowRun](t, call(t, f.app.handler, "GET", "/api/v1/workflow-runs/"+admitted.ID, "", token, nil))
		if got.Status == workflows.RunSuccess || got.Status == workflows.RunError {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("mounted actual broker node did not settle", got)
		}
		time.Sleep(time.Millisecond)
	}
	var out struct {
		Topic    string
		Count    int
		Messages []struct {
			Partition   int32
			Offset      int64
			TimestampMS *int64 `json:"timestamp_ms"`
			Key, Value  *string
		}
	}
	if got.Status != workflows.RunSuccess || len(got.Nodes) != 1 || json.Unmarshal(got.Nodes[0].Output, &out) != nil || out.Topic != "fixture" || out.Count != 1 || len(out.Messages) != 1 || out.Messages[0].Partition != 0 || out.Messages[0].Offset != 0 || out.Messages[0].TimestampMS == nil || *out.Messages[0].TimestampMS != 1700000000000 || out.Messages[0].Key == nil || *out.Messages[0].Key != "private-key" || out.Messages[0].Value == nil || !strings.Contains(*out.Messages[0].Value, `"answer"`) {
		t.Fatal("actual borrowed broker node unavailable", got, string(got.Nodes[0].Output))
	}
	if peer.count(18) < 1 || peer.count(3) < 1 || peer.count(2) < 1 || peer.count(1) < 1 {
		t.Fatal("mounted node did not execute actual encoded Kafka request sequence", peer.count(18), peer.count(3), peer.count(2), peer.count(1))
	}
	if len(got.Nodes[0].Logs) == 0 || !strings.Contains(strings.Join(got.Nodes[0].Logs, "\n"), "broker_peek: 1 messages from 'fixture'") {
		t.Fatal(got.Nodes[0])
	}
}

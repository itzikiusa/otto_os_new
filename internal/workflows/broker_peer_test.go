package workflows

import (
	"encoding/binary"
	"fmt"
	"github.com/twmb/franz-go/pkg/kmsg"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"testing"
)

var workflowKafkaTopicID = [16]byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16}

// Narrow test-only reuse of internal/brokers/kafka_peer_test.go (frozen helper).
// Real length/correlation/header/body encoding over private loopback sockets.
// The peer contains no adapter decisions, retry/pool logic, or canned feature
// DTOs: callbacks inspect actual upstream request structures.
type workflowKafkaPeer struct {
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

func newWorkflowKafkaPeer(t *testing.T, handler func(kmsg.Request) (kmsg.Response, error)) *workflowKafkaPeer {
	t.Helper()
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	return newWorkflowKafkaPeerListener(t, l, handler)
}
func newWorkflowKafkaPeerListener(t *testing.T, l net.Listener, handler func(kmsg.Request) (kmsg.Response, error)) *workflowKafkaPeer {
	p := &workflowKafkaPeer{t: t, listener: l, connections: map[net.Conn]bool{}, handler: handler}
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
func (p *workflowKafkaPeer) Close() {
	p.listener.Close()
	p.mu.Lock()
	for c := range p.connections {
		c.Close()
	}
	p.mu.Unlock()
	p.wg.Wait()
}
func (p *workflowKafkaPeer) Address() string { return p.listener.Addr().String() }
func (p *workflowKafkaPeer) serve(c net.Conn) {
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
func (p *workflowKafkaPeer) metadata() *kmsg.MetadataResponse {
	r := kmsg.NewPtrMetadataResponse()
	a := p.listener.Addr().(*net.TCPAddr)
	r.Brokers = []kmsg.MetadataResponseBroker{{NodeID: 1, Host: "127.0.0.1", Port: int32(a.Port)}}
	r.ControllerID = 1
	cluster := "fixture-cluster"
	r.ClusterID = &cluster
	topic := "fixture"
	r.Topics = []kmsg.MetadataResponseTopic{{Topic: &topic, TopicID: workflowKafkaTopicID, Partitions: []kmsg.MetadataResponseTopicPartition{{Partition: 0, Leader: 1, Replicas: []int32{1}, ISR: []int32{1}}}}}
	return r
}
func (p *workflowKafkaPeer) count(key int16) int {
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

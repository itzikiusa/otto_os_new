package brokershttp

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/twmb/franz-go/pkg/kmsg"
	"otto/internal/auth"
	"otto/internal/brokers"
	"otto/internal/identity"
	"otto/internal/workspaces"
)

type httpKafkaPeer struct {
	t           *testing.T
	listener    net.Listener
	mu          sync.Mutex
	connections map[net.Conn]bool
	requests    []kmsg.Request
	wg          sync.WaitGroup
	handler     func(*httpKafkaPeer, kmsg.Request) (kmsg.Response, error)
}

func newHTTPKafkaPeer(t *testing.T, handler func(*httpKafkaPeer, kmsg.Request) (kmsg.Response, error)) *httpKafkaPeer {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := &httpKafkaPeer{
		t:           t,
		listener:    l,
		connections: make(map[net.Conn]bool),
		handler:     handler,
	}
	p.wg.Add(1)
	go func() {
		defer p.wg.Done()
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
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

func (p *httpKafkaPeer) Close() {
	p.listener.Close()
	p.mu.Lock()
	for c := range p.connections {
		c.Close()
	}
	p.mu.Unlock()
	p.wg.Wait()
}

func (p *httpKafkaPeer) Address() string { return p.listener.Addr().String() }

func (p *httpKafkaPeer) metadata() *kmsg.MetadataResponse {
	r := kmsg.NewPtrMetadataResponse()
	a := p.listener.Addr().(*net.TCPAddr)
	r.Brokers = []kmsg.MetadataResponseBroker{{NodeID: 1, Host: "127.0.0.1", Port: int32(a.Port)}}
	r.ControllerID = 1
	cid := "http-fixture-cluster"
	r.ClusterID = &cid
	topic := "orders"
	r.Topics = []kmsg.MetadataResponseTopic{{
		Topic: &topic,
		Partitions: []kmsg.MetadataResponseTopicPartition{{
			Partition: 0,
			Leader:    1,
			Replicas:  []int32{1},
			ISR:       []int32{1},
		}},
	}}
	return r
}

func (p *httpKafkaPeer) coordinator() *kmsg.FindCoordinatorResponse {
	md := p.metadata()
	out := kmsg.NewPtrFindCoordinatorResponse()
	out.NodeID = 1
	out.Host = md.Brokers[0].Host
	out.Port = md.Brokers[0].Port
	return out
}

func (p *httpKafkaPeer) count(key int16) int {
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

func (p *httpKafkaPeer) totalCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.requests)
}

func (p *httpKafkaPeer) serve(c net.Conn) {
	defer p.wg.Done()
	defer func() {
		c.Close()
		p.mu.Lock()
		delete(p.connections, c)
		p.mu.Unlock()
	}()
	for {
		var h [4]byte
		if _, err := io.ReadFull(c, h[:]); err != nil {
			return
		}
		size := binary.BigEndian.Uint32(h[:])
		if size < 10 || size > 8<<20 {
			return
		}
		b := make([]byte, size)
		if _, err := io.ReadFull(c, b); err != nil {
			return
		}
		key := int16(binary.BigEndian.Uint16(b))
		version := int16(binary.BigEndian.Uint16(b[2:]))
		correlation := binary.BigEndian.Uint32(b[4:])
		clientLen := int(int16(binary.BigEndian.Uint16(b[8:])))
		at := 10
		if clientLen >= 0 {
			if at+clientLen > len(b) {
				return
			}
			at += clientLen
		}
		req := kmsg.RequestForKey(key)
		if req == nil {
			return
		}
		req.SetVersion(version)
		if req.IsFlexible() {
			if at >= len(b) || b[at] != 0 {
				return
			}
			at++
		}
		if err := req.ReadFrom(b[at:]); err != nil {
			return
		}
		p.mu.Lock()
		p.requests = append(p.requests, req)
		p.mu.Unlock()

		var resp kmsg.Response
		var err error
		if key == 18 {
			r := kmsg.NewPtrApiVersionsResponse()
			for _, v := range [][2]int16{{18, 3}, {3, 8}, {2, 4}, {16, 3}, {15, 4}, {9, 5}, {10, 2}} {
				r.ApiKeys = append(r.ApiKeys, kmsg.ApiVersionsResponseApiKey{ApiKey: v[0], MaxVersion: v[1]})
			}
			resp = r
		} else if p.handler != nil {
			resp, err = p.handler(p, req)
		} else if key == 3 {
			resp = p.metadata()
		} else {
			err = fmt.Errorf("unexpected API %d", key)
		}
		if err != nil || resp == nil {
			return
		}
		resp.SetVersion(version)
		out := make([]byte, 4)
		out = binary.BigEndian.AppendUint32(out, correlation)
		if resp.IsFlexible() && key != 18 {
			out = append(out, 0)
		}
		out = resp.AppendTo(out)
		binary.BigEndian.PutUint32(out, uint32(len(out)-4))
		if _, err = c.Write(out); err != nil {
			return
		}
	}
}

func (f *fixture) createClusterAt(t *testing.T, bootstrap string, workspace *string) string {
	t.Helper()
	c, err := f.svc.CreateCluster(context.Background(), workspace, f.user.ID, brokers.UpsertClusterReq{
		Name:             "groups-fixture",
		BootstrapServers: bootstrap,
		SecurityProtocol: brokers.Plaintext,
	})
	if err != nil {
		t.Fatal(err)
	}
	return c.ID
}

func (f *fixture) callWithToken(method, path, token string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "/api/v1"+path, nil)
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	return w
}

func TestGroupsHTTPAuthzFailsClosedBeforeCacheOrPeerAndValidatesQuery(t *testing.T) {
	f := setup(t, true)
	ctx := context.Background()

	peer := newHTTPKafkaPeer(t, func(p *httpKafkaPeer, req kmsg.Request) (kmsg.Response, error) {
		switch r := req.(type) {
		case *kmsg.MetadataRequest:
			return p.metadata(), nil
		case *kmsg.ListGroupsRequest:
			out := kmsg.NewPtrListGroupsResponse()
			out.Groups = []kmsg.ListGroupsResponseGroup{{Group: "orders-cg", ProtocolType: "consumer"}}
			return out, nil
		case *kmsg.FindCoordinatorRequest:
			return p.coordinator(), nil
		case *kmsg.DescribeGroupsRequest:
			out := kmsg.NewPtrDescribeGroupsResponse()
			for _, g := range r.Groups {
				out.Groups = append(out.Groups, kmsg.DescribeGroupsResponseGroup{Group: g, State: "Stable", ProtocolType: "consumer"})
			}
			return out, nil
		case *kmsg.OffsetFetchRequest:
			out := kmsg.NewPtrOffsetFetchResponse()
			out.Topics = []kmsg.OffsetFetchResponseTopic{{
				Topic:      "orders",
				Partitions: []kmsg.OffsetFetchResponseTopicPartition{{Partition: 0, Offset: 3}},
			}}
			return out, nil
		case *kmsg.ListOffsetsRequest:
			out := kmsg.NewPtrListOffsetsResponse()
			for _, topic := range r.Topics {
				row := kmsg.ListOffsetsResponseTopic{Topic: topic.Topic}
				for _, part := range topic.Partitions {
					offset := int64(10)
					if part.Timestamp == -2 {
						offset = 0
					}
					row.Partitions = append(row.Partitions, kmsg.ListOffsetsResponseTopicPartition{Partition: part.Partition, Offset: offset})
				}
				out.Topics = append(out.Topics, row)
			}
			return out, nil
		}
		return nil, fmt.Errorf("unexpected API %d", req.Key())
	})

	clusterID := f.createClusterAt(t, peer.Address(), &f.workspace)
	base := "/brokers/clusters/" + clusterID + "/groups"

	outsider, err := identity.New(f.store).Create(ctx, "outsider", "unused", "Outsider", false)
	if err != nil {
		t.Fatal(err)
	}
	outsiderToken, _, err := auth.New(f.store).IssueAPIToken(ctx, outsider.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	viewer, err := identity.New(f.store).Create(ctx, "viewer", "unused", "Viewer", false)
	if err != nil {
		t.Fatal(err)
	}
	if err = workspaces.New(f.store).SetMember(ctx, f.workspace, viewer.ID, workspaces.Viewer); err != nil {
		t.Fatal(err)
	}
	viewerToken, _, err := auth.New(f.store).IssueAPIToken(ctx, viewer.ID, nil)
	if err != nil {
		t.Fatal(err)
	}

	// Pre-warm catalog cache via authorized Viewer so unauthorized probes would hit cache if authz leaked.
	w := f.callWithToken("GET", base+"?view=catalog", viewerToken)
	if w.Code != 200 {
		t.Fatalf("viewer catalog failed: %d %s", w.Code, w.Body.String())
	}
	var warm brokers.GroupCatalogResponse
	if err = json.Unmarshal(w.Body.Bytes(), &warm); err != nil {
		t.Fatal(err)
	}
	peerBefore := peer.totalCount()

	// Anonymous requests fail closed (401) with 0 peer or cache calls.
	for _, q := range []string{"", "?view=catalog", fmt.Sprintf("?since=%d&generation=%d", warm.Seq, warm.Generation)} {
		resp := f.callWithToken("GET", base+q, "")
		if resp.Code != 401 {
			t.Fatalf("anonymous %s: want 401, got %d %s", q, resp.Code, resp.Body.String())
		}
	}

	// Unauthorized outsider fails closed (403) BEFORE touching cache or Kafka peer.
	for _, q := range []string{"", "?view=catalog", fmt.Sprintf("?since=%d&generation=%d", warm.Seq, warm.Generation), "?since=bad"} {
		resp := f.callWithToken("GET", base+q, outsiderToken)
		if resp.Code != 403 {
			t.Fatalf("outsider %s: want 403, got %d %s", q, resp.Code, resp.Body.String())
		}
	}
	if peer.totalCount() != peerBefore {
		t.Fatalf("unauthorized requests touched peer: %d -> %d", peerBefore, peer.totalCount())
	}

	// Authorized Viewer invalid/duplicate query parameters return 400 with 0 peer calls.
	badQueries := []string{
		"?since=abc",
		"?since=-1",
		"?since=",
		"?since=1&since=2",
		"?since=0&generation=abc",
		"?since=0&generation=-5",
		"?since=0&generation=1&generation=2",
		"?generation=1",
		"?view=bogus",
		"?view=",
		"?view=catalog&view=catalog",
		"?since=0&view=catalog",
	}
	for _, q := range badQueries {
		resp := f.callWithToken("GET", base+q, viewerToken)
		if resp.Code != 400 {
			t.Fatalf("query %q: want 400, got %d %s", q, resp.Code, resp.Body.String())
		}
	}
	if peer.totalCount() != peerBefore {
		t.Fatalf("invalid query requests touched peer: %d -> %d", peerBefore, peer.totalCount())
	}
}

func TestGroupsHTTPBareListCatalogHeldLagDeltaAndMonotonicGeneration(t *testing.T) {
	f := setup(t, true)
	enteredLag := make(chan struct{})
	releaseLag := make(chan struct{})
	var enterOnce, releaseOnce sync.Once
	defer releaseOnce.Do(func() { close(releaseLag) })

	peer := newHTTPKafkaPeer(t, func(p *httpKafkaPeer, req kmsg.Request) (kmsg.Response, error) {
		switch r := req.(type) {
		case *kmsg.MetadataRequest:
			return p.metadata(), nil
		case *kmsg.ListGroupsRequest:
			out := kmsg.NewPtrListGroupsResponse()
			out.Groups = []kmsg.ListGroupsResponseGroup{
				{Group: "orders-cg", ProtocolType: "consumer"},
				{Group: "connect-sink", ProtocolType: "connect"},
			}
			return out, nil
		case *kmsg.FindCoordinatorRequest:
			return p.coordinator(), nil
		case *kmsg.DescribeGroupsRequest:
			out := kmsg.NewPtrDescribeGroupsResponse()
			for _, g := range r.Groups {
				proto := "consumer"
				if g == "connect-sink" {
					proto = "connect"
				}
				out.Groups = append(out.Groups, kmsg.DescribeGroupsResponseGroup{
					Group:        g,
					State:        "Stable",
					ProtocolType: proto,
					Members:      []kmsg.DescribeGroupsResponseGroupMember{{MemberID: "m1"}},
				})
			}
			return out, nil
		case *kmsg.OffsetFetchRequest:
			enterOnce.Do(func() { close(enteredLag) })
			<-releaseLag
			out := kmsg.NewPtrOffsetFetchResponse()
			out.Topics = []kmsg.OffsetFetchResponseTopic{{
				Topic:      "orders",
				Partitions: []kmsg.OffsetFetchResponseTopicPartition{{Partition: 0, Offset: 4}},
			}}
			return out, nil
		case *kmsg.ListOffsetsRequest:
			out := kmsg.NewPtrListOffsetsResponse()
			for _, topic := range r.Topics {
				row := kmsg.ListOffsetsResponseTopic{Topic: topic.Topic}
				for _, part := range topic.Partitions {
					offset := int64(15)
					if part.Timestamp == -2 {
						offset = 0
					}
					row.Partitions = append(row.Partitions, kmsg.ListOffsetsResponseTopicPartition{Partition: part.Partition, Offset: offset})
				}
				out.Topics = append(out.Topics, row)
			}
			return out, nil
		}
		return nil, fmt.Errorf("unexpected API %d", req.Key())
	})

	clusterID := f.createClusterAt(t, peer.Address(), nil)
	base := "/brokers/clusters/" + clusterID + "/groups"

	// Bare-list GET /groups stays intact as []GroupSummary (no total_lag / lag_pending).
	bareResp := f.call("GET", base, "")
	if bareResp.Code != 200 {
		t.Fatalf("bare GET /groups failed: %d %s", bareResp.Code, bareResp.Body.String())
	}
	if strings.Contains(bareResp.Body.String(), `"total_lag"`) || strings.Contains(bareResp.Body.String(), `"lag_pending"`) {
		t.Fatalf("bare GET /groups leaked catalog fields: %s", bareResp.Body.String())
	}
	var bare []brokers.GroupSummary
	if err := json.Unmarshal(bareResp.Body.Bytes(), &bare); err != nil || len(bare) != 2 {
		t.Fatalf("bare GET /groups decode failed: %v %s", err, bareResp.Body.String())
	}

	// Held lag leaves initial catalog row pending with explicit total_lag:null.
	catResp := f.call("GET", base+"?view=catalog", "")
	if catResp.Code != 200 {
		t.Fatalf("catalog failed: %d %s", catResp.Code, catResp.Body.String())
	}
	select {
	case <-enteredLag:
	case <-time.After(2 * time.Second):
		t.Fatal("lag worker never entered OffsetFetch")
	}
	if !strings.Contains(catResp.Body.String(), `"group_id":"orders-cg","state":"Stable","protocol_type":"consumer","members":1,"total_lag":null,"lag_pending":true`) {
		t.Fatalf("unexpected pending catalog JSON: %s", catResp.Body.String())
	}
	var cat1 brokers.GroupCatalogResponse
	if err := json.Unmarshal(catResp.Body.Bytes(), &cat1); err != nil {
		t.Fatal(err)
	}
	if cat1.Generation != 1 || !cat1.LagPending {
		t.Fatalf("expected generation=1, lag_pending=true, got %+v", cat1)
	}

	// Release lag sweep and wait for delta poll to observe the single published update.
	releaseOnce.Do(func() { close(releaseLag) })
	listBefore := peer.count(16)
	var delta1 brokers.GroupLagDeltasResponse
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		w := f.call("GET", fmt.Sprintf("%s?since=%d&generation=%d", base, cat1.Seq, cat1.Generation), "")
		if w.Code != 200 {
			t.Fatalf("delta poll failed: %d %s", w.Code, w.Body.String())
		}
		if err := json.Unmarshal(w.Body.Bytes(), &delta1); err != nil {
			t.Fatal(err)
		}
		if !delta1.LagPending && len(delta1.Deltas) > 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if delta1.Resync || delta1.LagPending || delta1.Seq <= cat1.Seq {
		t.Fatalf("unexpected completed delta: %+v (cat1.Seq=%d)", delta1, cat1.Seq)
	}
	if len(delta1.Deltas) != 1 || delta1.Deltas[0].GroupID != "orders-cg" || delta1.Deltas[0].TotalLag == nil || *delta1.Deltas[0].TotalLag != 11 || delta1.Deltas[0].LagPending {
		t.Fatalf("expected single orders-cg delta with lag 11, got %+v", delta1.Deltas)
	}
	if peer.count(16) != listBefore {
		t.Fatalf("delta poll triggered discovery: %d -> %d", listBefore, peer.count(16))
	}

	// Repeat poll at new cursor -> empty deltas:[] and 0 Kafka RPCs.
	totalBefore := peer.totalCount()
	repeatResp := f.call("GET", fmt.Sprintf("%s?since=%d&generation=%d", base, delta1.Seq, cat1.Generation), "")
	if repeatResp.Code != 200 {
		t.Fatalf("repeat poll failed: %d %s", repeatResp.Code, repeatResp.Body.String())
	}
	if !strings.Contains(repeatResp.Body.String(), `"deltas":[]`) {
		t.Fatalf("expected non-nil empty deltas:[], got %s", repeatResp.Body.String())
	}
	if peer.count(16) != listBefore || peer.totalCount() != totalBefore {
		t.Fatalf("repeat poll touched peer: list=%d->%d total=%d->%d", listBefore, peer.count(16), totalBefore, peer.totalCount())
	}

	// Second catalog publication increments generation monotonically.
	cat2Resp := f.call("GET", base+"?view=catalog", "")
	if cat2Resp.Code != 200 {
		t.Fatalf("second catalog failed: %d %s", cat2Resp.Code, cat2Resp.Body.String())
	}
	var cat2 brokers.GroupCatalogResponse
	if err := json.Unmarshal(cat2Resp.Body.Bytes(), &cat2); err != nil {
		t.Fatal(err)
	}
	if cat2.Generation != 2 || cat2.LagPending {
		t.Fatalf("expected generation=2 and lag_pending=false, got %+v", cat2)
	}
}

func TestGroupsHTTPEvictionResyncAndUnknownACLLagNull(t *testing.T) {
	t.Run("eviction_returns_resync_and_isolates_replacement", func(t *testing.T) {
		f := setup(t, true)
		enteredA := make(chan struct{})
		releaseA := make(chan struct{})
		var enterAOnce, releaseAOnce sync.Once
		defer releaseAOnce.Do(func() { close(releaseA) })

		peerA := newHTTPKafkaPeer(t, func(p *httpKafkaPeer, req kmsg.Request) (kmsg.Response, error) {
			switch r := req.(type) {
			case *kmsg.MetadataRequest:
				return p.metadata(), nil
			case *kmsg.ListGroupsRequest:
				out := kmsg.NewPtrListGroupsResponse()
				out.Groups = []kmsg.ListGroupsResponseGroup{{Group: "orders-cg", ProtocolType: "consumer"}}
				return out, nil
			case *kmsg.FindCoordinatorRequest:
				return p.coordinator(), nil
			case *kmsg.DescribeGroupsRequest:
				out := kmsg.NewPtrDescribeGroupsResponse()
				for _, g := range r.Groups {
					out.Groups = append(out.Groups, kmsg.DescribeGroupsResponseGroup{Group: g, State: "Stable", ProtocolType: "consumer"})
				}
				return out, nil
			case *kmsg.OffsetFetchRequest:
				enterAOnce.Do(func() { close(enteredA) })
				<-releaseA
				out := kmsg.NewPtrOffsetFetchResponse()
				out.Topics = []kmsg.OffsetFetchResponseTopic{{
					Topic:      "orders",
					Partitions: []kmsg.OffsetFetchResponseTopicPartition{{Partition: 0, Offset: 10}},
				}}
				return out, nil
			case *kmsg.ListOffsetsRequest:
				out := kmsg.NewPtrListOffsetsResponse()
				for _, topic := range r.Topics {
					row := kmsg.ListOffsetsResponseTopic{Topic: topic.Topic}
					for _, part := range topic.Partitions {
						offset := int64(50) // lag 40
						if part.Timestamp == -2 {
							offset = 0
						}
						row.Partitions = append(row.Partitions, kmsg.ListOffsetsResponseTopicPartition{Partition: part.Partition, Offset: offset})
					}
					out.Topics = append(out.Topics, row)
				}
				return out, nil
			}
			return nil, fmt.Errorf("unexpected peerA API %d", req.Key())
		})

		peerB := newHTTPKafkaPeer(t, func(p *httpKafkaPeer, req kmsg.Request) (kmsg.Response, error) {
			switch r := req.(type) {
			case *kmsg.MetadataRequest:
				return p.metadata(), nil
			case *kmsg.ListGroupsRequest:
				out := kmsg.NewPtrListGroupsResponse()
				out.Groups = []kmsg.ListGroupsResponseGroup{{Group: "orders-cg", ProtocolType: "consumer"}}
				return out, nil
			case *kmsg.FindCoordinatorRequest:
				return p.coordinator(), nil
			case *kmsg.DescribeGroupsRequest:
				out := kmsg.NewPtrDescribeGroupsResponse()
				for _, g := range r.Groups {
					out.Groups = append(out.Groups, kmsg.DescribeGroupsResponseGroup{Group: g, State: "Stable", ProtocolType: "consumer"})
				}
				return out, nil
			case *kmsg.OffsetFetchRequest:
				out := kmsg.NewPtrOffsetFetchResponse()
				out.Topics = []kmsg.OffsetFetchResponseTopic{{
					Topic:      "orders",
					Partitions: []kmsg.OffsetFetchResponseTopicPartition{{Partition: 0, Offset: 10}},
				}}
				return out, nil
			case *kmsg.ListOffsetsRequest:
				out := kmsg.NewPtrListOffsetsResponse()
				for _, topic := range r.Topics {
					row := kmsg.ListOffsetsResponseTopic{Topic: topic.Topic}
					for _, part := range topic.Partitions {
						offset := int64(19) // lag 9
						if part.Timestamp == -2 {
							offset = 0
						}
						row.Partitions = append(row.Partitions, kmsg.ListOffsetsResponseTopicPartition{Partition: part.Partition, Offset: offset})
					}
					out.Topics = append(out.Topics, row)
				}
				return out, nil
			}
			return nil, fmt.Errorf("unexpected peerB API %d", req.Key())
		})

		clusterID := f.createClusterAt(t, peerA.Address(), nil)
		base := "/brokers/clusters/" + clusterID + "/groups"

		w := f.call("GET", base+"?view=catalog", "")
		if w.Code != 200 {
			t.Fatalf("peerA catalog failed: %d %s", w.Code, w.Body.String())
		}
		select {
		case <-enteredA:
		case <-time.After(2 * time.Second):
			t.Fatal("peerA sweep did not start")
		}
		var catA brokers.GroupCatalogResponse
		if err := json.Unmarshal(w.Body.Bytes(), &catA); err != nil {
			t.Fatal(err)
		}

		// Replace profile bootstrap servers via PATCH -> evicts peerA and cancels sweep.
		patchBody := fmt.Sprintf(`{"name":"replaced","bootstrap_servers":%q,"security_protocol":"plaintext"}`, peerB.Address())
		patchResp := f.call("PATCH", "/brokers/clusters/"+clusterID, patchBody)
		if patchResp.Code != 200 {
			t.Fatalf("PATCH cluster failed: %d %s", patchResp.Code, patchResp.Body.String())
		}

		resyncResp := f.call("GET", fmt.Sprintf("%s?since=%d&generation=%d", base, catA.Seq, catA.Generation), "")
		if resyncResp.Code != 200 {
			t.Fatalf("resync poll failed: %d %s", resyncResp.Code, resyncResp.Body.String())
		}
		var resync brokers.GroupLagDeltasResponse
		if err := json.Unmarshal(resyncResp.Body.Bytes(), &resync); err != nil {
			t.Fatal(err)
		}
		if !resync.Resync || !strings.Contains(resyncResp.Body.String(), `"resync":true`) || !strings.Contains(resyncResp.Body.String(), `"deltas":[]`) {
			t.Fatalf("expected resync:true with empty deltas:[], got %s", resyncResp.Body.String())
		}

		// Reload on peerB and verify stale peerA cannot overwrite lag 9.
		catBResp := f.call("GET", base+"?view=catalog", "")
		if catBResp.Code != 200 {
			t.Fatalf("peerB catalog failed: %d %s", catBResp.Code, catBResp.Body.String())
		}
		var catB brokers.GroupCatalogResponse
		if err := json.Unmarshal(catBResp.Body.Bytes(), &catB); err != nil {
			t.Fatal(err)
		}
		if catB.Generation <= catA.Generation || catB.LagPending || catB.Groups[0].TotalLag == nil || *catB.Groups[0].TotalLag != 9 {
			t.Fatalf("unexpected peerB catalog: %+v", catB)
		}
		releaseAOnce.Do(func() { close(releaseA) })
		time.Sleep(50 * time.Millisecond)

		checkB := f.call("GET", fmt.Sprintf("%s?since=%d&generation=%d", base, catB.Seq, catB.Generation), "")
		if checkB.Code != 200 || !strings.Contains(checkB.Body.String(), `"deltas":[]`) {
			t.Fatalf("stale peerA polluted peerB: %d %s", checkB.Code, checkB.Body.String())
		}
	})

	t.Run("unknown_empty_offset_and_acl_lag_publish_null", func(t *testing.T) {
		f := setup(t, true)
		peer := newHTTPKafkaPeer(t, func(p *httpKafkaPeer, req kmsg.Request) (kmsg.Response, error) {
			switch r := req.(type) {
			case *kmsg.MetadataRequest:
				return p.metadata(), nil
			case *kmsg.ListGroupsRequest:
				out := kmsg.NewPtrListGroupsResponse()
				out.Groups = []kmsg.ListGroupsResponseGroup{
					{Group: "acl-cg", ProtocolType: "consumer"},
					{Group: "empty-cg", ProtocolType: "consumer"},
					{Group: "ok-cg", ProtocolType: "consumer"},
				}
				return out, nil
			case *kmsg.FindCoordinatorRequest:
				return p.coordinator(), nil
			case *kmsg.DescribeGroupsRequest:
				out := kmsg.NewPtrDescribeGroupsResponse()
				for _, g := range r.Groups {
					out.Groups = append(out.Groups, kmsg.DescribeGroupsResponseGroup{Group: g, State: "Stable", ProtocolType: "consumer"})
				}
				return out, nil
			case *kmsg.OffsetFetchRequest:
				out := kmsg.NewPtrOffsetFetchResponse()
				switch r.Group {
				case "acl-cg":
					out.ErrorCode = 30
				case "empty-cg":
				case "ok-cg":
					out.Topics = []kmsg.OffsetFetchResponseTopic{{
						Topic:      "orders",
						Partitions: []kmsg.OffsetFetchResponseTopicPartition{{Partition: 0, Offset: 5}},
					}}
				}
				return out, nil
			case *kmsg.ListOffsetsRequest:
				out := kmsg.NewPtrListOffsetsResponse()
				for _, topic := range r.Topics {
					row := kmsg.ListOffsetsResponseTopic{Topic: topic.Topic}
					for _, part := range topic.Partitions {
						offset := int64(10)
						if part.Timestamp == -2 {
							offset = 0
						}
						row.Partitions = append(row.Partitions, kmsg.ListOffsetsResponseTopicPartition{Partition: part.Partition, Offset: offset})
					}
					out.Topics = append(out.Topics, row)
				}
				return out, nil
			}
			return nil, fmt.Errorf("unexpected API %d", req.Key())
		})

		clusterID := f.createClusterAt(t, peer.Address(), nil)
		w := f.call("GET", "/brokers/clusters/"+clusterID+"/groups?view=catalog", "")
		if w.Code != 200 {
			t.Fatalf("catalog failed: %d %s", w.Code, w.Body.String())
		}
		body := w.Body.String()
		if !strings.Contains(body, `"group_id":"acl-cg","state":"Stable","protocol_type":"consumer","members":0,"total_lag":null,"lag_pending":false`) {
			t.Fatalf("acl-cg missing null total_lag: %s", body)
		}
		if !strings.Contains(body, `"group_id":"empty-cg","state":"Stable","protocol_type":"consumer","members":0,"total_lag":null,"lag_pending":false`) {
			t.Fatalf("empty-cg missing null total_lag: %s", body)
		}
		if !strings.Contains(body, `"group_id":"ok-cg","state":"Stable","protocol_type":"consumer","members":0,"total_lag":5,"lag_pending":false`) {
			t.Fatalf("ok-cg missing total_lag=5: %s", body)
		}
	})
}

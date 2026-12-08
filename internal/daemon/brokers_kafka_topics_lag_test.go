package daemon

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/twmb/franz-go/pkg/kmsg"
	"otto/internal/access"
	"otto/internal/dbdrivers/testwire"
	"otto/internal/secrets"
	"otto/internal/state"
	"otto/internal/workspaces"
)

type syntheticKafkaBroker struct {
	server        *testwire.Server
	connections   atomic.Int32
	metadataHits  atomic.Int32
	listGroupHits atomic.Int32
	descGroupHits atomic.Int32
	offsetHits    atomic.Int32
}

func startSyntheticKafkaBroker(t *testing.T, topics []string, groupName string, committed, high int64) *syntheticKafkaBroker {
	t.Helper()
	b := &syntheticKafkaBroker{}
	b.server = testwire.Listen(t, func(c net.Conn) {
		b.connections.Add(1)
		b.serve(c, topics, groupName, committed, high)
	})
	return b
}

func (b *syntheticKafkaBroker) serve(c net.Conn, topics []string, groupName string, committed, high int64) {
	defer c.Close()
	port := int32(b.server.Port())
	for {
		var hdr [4]byte
		if _, err := io.ReadFull(c, hdr[:]); err != nil {
			return
		}
		size := binary.BigEndian.Uint32(hdr[:])
		if size < 10 || size > 4<<20 {
			return
		}
		pkt := make([]byte, size)
		if _, err := io.ReadFull(c, pkt); err != nil {
			return
		}
		key := int16(binary.BigEndian.Uint16(pkt))
		ver := int16(binary.BigEndian.Uint16(pkt[2:]))
		corr := binary.BigEndian.Uint32(pkt[4:])
		clientLen := int(int16(binary.BigEndian.Uint16(pkt[8:])))
		at := 10
		if clientLen >= 0 {
			if at+clientLen > len(pkt) {
				return
			}
			at += clientLen
		}
		req := kmsg.RequestForKey(key)
		if req == nil {
			return
		}
		req.SetVersion(ver)
		if req.IsFlexible() {
			if at >= len(pkt) {
				return
			}
			at++
		}
		if req.ReadFrom(pkt[at:]) != nil {
			return
		}
		var resp kmsg.Response
		switch r := req.(type) {
		case *kmsg.ApiVersionsRequest:
			out := kmsg.NewPtrApiVersionsResponse()
			for _, v := range [][2]int16{{18, 3}, {3, 8}, {2, 4}, {16, 3}, {15, 4}, {9, 5}, {10, 2}} {
				out.ApiKeys = append(out.ApiKeys, kmsg.ApiVersionsResponseApiKey{ApiKey: v[0], MaxVersion: v[1]})
			}
			resp = out
		case *kmsg.MetadataRequest:
			b.metadataHits.Add(1)
			out := kmsg.NewPtrMetadataResponse()
			out.Brokers = []kmsg.MetadataResponseBroker{{NodeID: 1, Host: "127.0.0.1", Port: port}}
			out.ControllerID = 1
			cid := "otto-kafka-fixture"
			out.ClusterID = &cid
			for i, name := range topics {
				n := name
				var tid [16]byte
				tid[0] = byte(i + 1)
				out.Topics = append(out.Topics, kmsg.MetadataResponseTopic{
					Topic:      &n,
					TopicID:    tid,
					Partitions: []kmsg.MetadataResponseTopicPartition{{Partition: 0, Leader: 1, Replicas: []int32{1}, ISR: []int32{1}}},
				})
			}
			resp = out
		case *kmsg.ListGroupsRequest:
			b.listGroupHits.Add(1)
			out := kmsg.NewPtrListGroupsResponse()
			out.Groups = []kmsg.ListGroupsResponseGroup{{Group: groupName, ProtocolType: "consumer"}}
			resp = out
		case *kmsg.FindCoordinatorRequest:
			out := kmsg.NewPtrFindCoordinatorResponse()
			out.NodeID = 1
			out.Host = "127.0.0.1"
			out.Port = port
			resp = out
		case *kmsg.DescribeGroupsRequest:
			b.descGroupHits.Add(1)
			out := kmsg.NewPtrDescribeGroupsResponse()
			out.Groups = []kmsg.DescribeGroupsResponseGroup{{
				Group:        groupName,
				State:        "Stable",
				ProtocolType: "consumer",
				Protocol:     "range",
				Members:      []kmsg.DescribeGroupsResponseGroupMember{{MemberID: "m-1", ClientID: "otto-fixture-consumer", ClientHost: "127.0.0.1", MemberAssignment: []byte{0}}},
			}}
			resp = out
		case *kmsg.OffsetFetchRequest:
			b.offsetHits.Add(1)
			out := kmsg.NewPtrOffsetFetchResponse()
			out.Topics = []kmsg.OffsetFetchResponseTopic{{
				Topic:      topics[0],
				Partitions: []kmsg.OffsetFetchResponseTopicPartition{{Partition: 0, Offset: committed}},
			}}
			resp = out
		case *kmsg.ListOffsetsRequest:
			out := kmsg.NewPtrListOffsetsResponse()
			for _, topic := range r.Topics {
				tResp := kmsg.ListOffsetsResponseTopic{Topic: topic.Topic}
				for _, part := range topic.Partitions {
					off := high
					if part.Timestamp == -2 {
						off = 0
					}
					tResp.Partitions = append(tResp.Partitions, kmsg.ListOffsetsResponseTopicPartition{Partition: part.Partition, Offset: off})
				}
				out.Topics = append(out.Topics, tResp)
			}
			resp = out
		default:
			return
		}
		resp.SetVersion(ver)
		out := make([]byte, 4)
		out = binary.BigEndian.AppendUint32(out, corr)
		if resp.IsFlexible() && key != 18 {
			out = append(out, 0)
		}
		out = resp.AppendTo(out)
		binary.BigEndian.PutUint32(out, uint32(len(out)-4))
		if _, err := c.Write(out); err != nil {
			return
		}
	}
}

func TestIntegratedConnectorsKafkaTopicsGroupsAndLagProof(t *testing.T) {
	t.Parallel()
	const primaryTopic = "orders-events"
	const bidiTopic = "alerts_התראות"
	const groupName = "billing-consumers"

	broker := startSyntheticKafkaBroker(t, []string{primaryTopic, bidiTopic}, groupName, 3, 10)

	f := integrated(t, func(_ *state.Store, o *BootOptions) {
		o.Secrets = secrets.NewFileStore(t.TempDir())
	})
	handler := f.app.handler
	ctx := context.Background()

	root, rootToken := seedAccount(t, f, "kafka-root", true)
	outsider, outsiderToken := seedAccount(t, f, "kafka-outsider", false)
	if err := access.NewGrantsRepo(f.store).SetGrants(ctx, outsider.ID, []access.Grant{{Feature: access.Database, Capability: access.View}}); err != nil {
		t.Fatal(err)
	}
	ws, err := workspaces.New(f.store).Create(ctx, "Connectors Kafka", t.TempDir(), root.ID)
	if err != nil {
		t.Fatal(err)
	}

	bootstrap := fmt.Sprintf("127.0.0.1:%d", broker.server.Port())
	createBody, _ := json.Marshal(map[string]any{
		"name":              "Saved Kafka ReadOnly",
		"bootstrap_servers": bootstrap,
		"security_protocol": "plaintext",
	})
	w := call(t, handler, "POST", "/api/v1/workspaces/"+ws.ID+"/brokers/clusters", string(createBody), rootToken, nil)
	status(t, w, 201)
	clusterID := jsonBody(t, w)["id"].(string)
	base := "/api/v1/brokers/clusters/" + clusterID

	status(t, call(t, handler, "GET", base+"/topics", "", "", nil), 401)
	if broker.connections.Load() != 0 {
		t.Fatalf("anonymous caller dialed Kafka broker: %d", broker.connections.Load())
	}

	w = call(t, handler, "GET", base+"/topics", "", rootToken, nil)
	status(t, w, 200)
	if !strings.Contains(w.Body.String(), primaryTopic) || !strings.Contains(w.Body.String(), bidiTopic) {
		t.Fatalf("Kafka topics response missing expected topics: %s", w.Body.String())
	}

	w = call(t, handler, "GET", base+"/groups", "", rootToken, nil)
	status(t, w, 200)
	if !strings.Contains(w.Body.String(), groupName) || !strings.Contains(w.Body.String(), "Stable") {
		t.Fatalf("Kafka groups response missing group summary: %s", w.Body.String())
	}

	w = call(t, handler, "GET", base+"/groups/"+groupName, "", rootToken, nil)
	status(t, w, 200)
	var detail struct {
		Name     string `json:"group_id"`
		State    string `json:"state"`
		TotalLag int64  `json:"total_lag"`
		Offsets  []struct {
			Topic     string `json:"topic"`
			Partition int32  `json:"partition"`
			Committed int64  `json:"current_offset"`
			LogEnd    int64  `json:"high_watermark"`
			Lag       int64  `json:"lag"`
		} `json:"offsets"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &detail); err != nil {
		t.Fatal(err, w.Body.String())
	}
	if detail.Name != groupName || detail.State != "Stable" || detail.TotalLag != 7 || len(detail.Offsets) != 1 ||
		detail.Offsets[0].Topic != primaryTopic || detail.Offsets[0].Partition != 0 ||
		detail.Offsets[0].Committed != 3 || detail.Offsets[0].LogEnd != 10 || detail.Offsets[0].Lag != 7 {
		t.Fatalf("unexpected Kafka group lag detail: %+v raw=%s", detail, w.Body.String())
	}
	status(t, call(t, handler, "POST", base+"/topics", `{"name":"denied","partitions":1}`, outsiderToken, nil), 403)
	if broker.metadataHits.Load() < 1 || broker.listGroupHits.Load() < 1 || broker.descGroupHits.Load() < 1 || broker.offsetHits.Load() < 1 {
		t.Fatalf("missing expected Kafka protocol calls: md=%d lg=%d dg=%d off=%d", broker.metadataHits.Load(), broker.listGroupHits.Load(), broker.descGroupHits.Load(), broker.offsetHits.Load())
	}
}

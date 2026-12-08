package native

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"github.com/twmb/franz-go/pkg/kgo"
	"github.com/twmb/franz-go/pkg/kmsg"
	"github.com/twmb/franz-go/pkg/kversion"
	"github.com/twmb/franz-go/pkg/sasl/plain"
	"github.com/twmb/franz-go/pkg/sasl/scram"
	"math"
	"math/rand/v2"
	"net"
	"strings"
	"sync"
	"time"
)

type KafkaConnSpec struct {
	BootstrapServers           string
	SecurityProtocol           SecurityProtocol
	SASLMechanism              *SASLMechanism
	SASLUsername, SASLPassword *string
	TLSSkipVerify              bool
}

type KafkaClientOptions struct {
	Lifecycle   context.Context
	DialContext func(context.Context, string, string) (net.Conn, error)
	TLSConfig   *tls.Config
}

type KafkaClient struct {
	partitions                map[string]kafkaPartitionCacheEntry
	ctx                       context.Context
	cancel                    context.CancelFunc
	spec                      KafkaConnSpec
	options                   KafkaClientOptions
	mu                        sync.Mutex
	closed                    bool
	closedDone                chan struct{}
	operations                sync.WaitGroup
	admission                 *kafkaAdmission
	consumer, admin, producer *kgo.Client
	adminWriter               *kgo.Client
	clients                   map[*kgo.Client]struct{}
	peek                      *kgo.Client
	groups                    []kafkaGroupClient
}
type kafkaGroupClient struct {
	group  string
	client *kgo.Client
}
type kafkaLease struct {
	owner  *KafkaClient
	client *kgo.Client
	group  string
	peek   bool
	once   sync.Once
}

// librdkafka broker.c uses inclusive integer 80..120 percent jitter and caps
// after applying it; its first two retry counters both use the 100ms base.
func sourceKafkaRetryBackoff(attempt, jitter int) time.Duration {
	shift := 0
	if attempt > 0 {
		shift = min(attempt-1, 34)
	}
	micros := int64(100) * (int64(1) << shift) * int64(jitter) * 10
	return time.Duration(min(micros, 1_000_000)) * time.Microsecond
}

func kafkaSourceConfig(spec KafkaConnSpec) map[string]string {
	out := map[string]string{"bootstrap.servers": spec.BootstrapServers, "security.protocol": spec.SecurityProtocol.Librdkafka(), "client.id": "otto-brokers", "socket.timeout.ms": "10000", "broker.address.family": "v4"}
	if spec.SecurityProtocol.UsesTLS() && spec.TLSSkipVerify {
		out["enable.ssl.certificate.verification"] = "false"
	}
	if spec.SecurityProtocol.UsesSASL() {
		m := Plain
		if spec.SASLMechanism != nil {
			m = *spec.SASLMechanism
		}
		out["sasl.mechanism"] = m.Librdkafka()
		if spec.SASLUsername != nil {
			out["sasl.username"] = *spec.SASLUsername
		}
		if spec.SASLPassword != nil {
			out["sasl.password"] = *spec.SASLPassword
		}
	}
	return out
}

func ConnectKafka(spec KafkaConnSpec, options KafkaClientOptions) (*KafkaClient, error) {
	parent := options.Lifecycle
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	// Freeze pointer values; profile mutation must create a new generation.
	if spec.SASLUsername != nil {
		x := *spec.SASLUsername
		spec.SASLUsername = &x
	}
	if spec.SASLPassword != nil {
		x := *spec.SASLPassword
		spec.SASLPassword = &x
	}
	if spec.SASLMechanism != nil {
		x := *spec.SASLMechanism
		spec.SASLMechanism = &x
	}
	if options.TLSConfig != nil {
		options.TLSConfig = options.TLSConfig.Clone()
	}
	c := &KafkaClient{ctx: ctx, cancel: cancel, spec: spec, options: options, closedDone: make(chan struct{}), clients: map[*kgo.Client]struct{}{}, admission: newKafkaAdmission(), partitions: map[string]kafkaPartitionCacheEntry{}}
	var e error
	c.consumer, e = c.newClient("metadata")
	if e != nil {
		cancel()
		return nil, e
	}
	return c, nil
}

func (c *KafkaClient) newClient(role string) (*kgo.Client, error) {
	seeds := []string{}
	for _, seed := range strings.Split(c.spec.BootstrapServers, ",") {
		if seed = strings.TrimSpace(seed); seed != "" {
			seeds = append(seeds, seed)
		}
	}
	if len(seeds) == 0 {
		return nil, errors.New("kafka: no bootstrap servers configured")
	}
	// Pinned source librdkafka OffsetFetch supports v0..v9 (request.c1501).
	// v10 replaces names with IDs and is not the source request contract.
	versions := kversion.Stable()
	versions.SetMaxKeyVersion(9, 9)
	opts := []kgo.Opt{kgo.MaxVersions(versions), kgo.WithContext(c.ctx), kgo.SeedBrokers(seeds...), kgo.ClientID("otto-brokers"), kgo.ConnIdleTimeout(0), kgo.Dialer(c.dial), kgo.RequestTimeoutOverhead(10 * time.Second), kgo.RetryBackoffFn(func(attempt int) time.Duration { return sourceKafkaRetryBackoff(attempt, 80+rand.IntN(41)) })}
	if c.spec.SecurityProtocol.UsesSASL() {
		var user, password string
		if c.spec.SASLUsername != nil {
			user = *c.spec.SASLUsername
		}
		if c.spec.SASLPassword != nil {
			password = *c.spec.SASLPassword
		}
		m := Plain
		if c.spec.SASLMechanism != nil {
			m = *c.spec.SASLMechanism
		}
		switch m {
		case ScramSHA256:
			opts = append(opts, kgo.SASL(scram.Auth{User: user, Pass: password}.AsSha256Mechanism()))
		case ScramSHA512:
			opts = append(opts, kgo.SASL(scram.Auth{User: user, Pass: password}.AsSha512Mechanism()))
		default:
			opts = append(opts, kgo.SASL(plain.Auth{User: user, Pass: password}.AsMechanism()))
		}
	}
	if role == "producer" {
		opts = append(opts, kgo.DisableIdempotentWrite(), kgo.RequiredAcks(kgo.AllISRAcks()), kgo.ProducerBatchCompression(kgo.NoCompression()), kgo.ProducerLinger(5*time.Millisecond), kgo.RecordDeliveryTimeout(300*time.Second), kgo.RecordRetries(math.MaxInt32), kgo.ProduceRequestTimeout(30*time.Second), kgo.MaxProduceRequestsInflightPerBroker(1_000_000), kgo.ProducerBatchMaxBytes(1_000_000), kgo.ProducerBatchMaxRecords(10_000), kgo.MaxBufferedRecords(math.MaxInt), kgo.MaxBufferedBytes(0), kgo.RecordPartitioner(sourceKafkaPartitioner{}), kgo.AllowAutoTopicCreation())
	}
	if role == "admin_writer" {
		// Admin writes have no idempotency token. A reply can be lost after
		// the controller applied the change, so only send the mutation once.
		opts = append(opts, kgo.RequestRetries(0))
	}
	if role == "peek" {
		opts = append(opts, kgo.FetchMaxWait(500*time.Millisecond), kgo.FetchMaxBytes(8*1024*1024), kgo.FetchMaxPartitionBytes(1024*1024))
	}
	client, e := kgo.NewClient(opts...)
	if e != nil {
		return nil, e
	}
	c.clients[client] = struct{}{}
	return client, nil
}

func (c *KafkaClient) dial(ctx context.Context, _ string, address string) (net.Conn, error) {
	setup, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	dial := c.options.DialContext
	if dial == nil {
		dial = (&net.Dialer{}).DialContext
	}
	conn, e := dial(setup, "tcp4", address)
	if e != nil {
		return nil, e
	}
	if c.spec.SecurityProtocol.UsesTLS() {
		cfg := &tls.Config{}
		if c.options.TLSConfig != nil {
			cfg = c.options.TLSConfig.Clone()
		}
		cfg.InsecureSkipVerify = c.spec.TLSSkipVerify
		host, _, e := net.SplitHostPort(address)
		if e != nil {
			conn.Close()
			return nil, e
		}
		cfg.ServerName = host
		secure := tls.Client(conn, cfg)
		if e = secure.HandshakeContext(setup); e != nil {
			conn.Close()
			return nil, e
		}
		conn = secure
	}
	return &kafkaSocketConn{Conn: conn}, nil
}

type kafkaSocketConn struct{ net.Conn }

func (c *kafkaSocketConn) SetReadDeadline(d time.Time) error {
	if !d.IsZero() {
		max := time.Now().Add(10 * time.Second)
		if d.After(max) {
			d = max
		}
	}
	return c.Conn.SetReadDeadline(d)
}
func (c *kafkaSocketConn) SetWriteDeadline(d time.Time) error {
	if !d.IsZero() {
		max := time.Now().Add(10 * time.Second)
		if d.After(max) {
			d = max
		}
	}
	return c.Conn.SetWriteDeadline(d)
}

func (c *KafkaClient) role(cell **kgo.Client, name string) (*kgo.Client, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, kgo.ErrClientClosed
	}
	if *cell == nil {
		client, e := c.newClient(name)
		if e != nil {
			return nil, e
		}
		*cell = client
	}
	return *cell, nil
}
func (c *KafkaClient) adminClient() (*kgo.Client, error) { return c.role(&c.admin, "admin") }
func (c *KafkaClient) adminWriteClient() (*kgo.Client, error) {
	return c.role(&c.adminWriter, "admin_writer")
}
func (c *KafkaClient) producerClient() (*kgo.Client, error) {
	return c.role(&c.producer, "producer")
}
func (c *KafkaClient) leasePeek() (*kafkaLease, error)              { return c.lease("", true) }
func (c *KafkaClient) leaseGroup(group string) (*kafkaLease, error) { return c.lease(group, false) }
func (c *KafkaClient) lease(group string, peek bool) (*kafkaLease, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, kgo.ErrClientClosed
	}
	var client *kgo.Client
	if peek {
		client = c.peek
		c.peek = nil
	} else {
		for i, g := range c.groups {
			if g.group == group {
				client = g.client
				c.groups = append(c.groups[:i], c.groups[i+1:]...)
				break
			}
		}
	}
	if client == nil {
		role := "group"
		if peek {
			role = "peek"
		}
		var e error
		client, e = c.newClient(role)
		if e != nil {
			return nil, e
		}
	}
	return &kafkaLease{owner: c, client: client, group: group, peek: peek}, nil
}
func (l *kafkaLease) Close() {
	l.once.Do(func() {
		c := l.owner
		var evicted *kgo.Client
		c.mu.Lock()
		if c.closed {
			evicted = l.client
		} else if l.peek {
			if c.peek == nil {
				c.peek = l.client
			} else {
				evicted = l.client
			}
		} else {
			duplicate := false
			for _, g := range c.groups {
				if g.group == l.group {
					duplicate = true
					break
				}
			}
			if duplicate {
				evicted = l.client
			} else {
				c.groups = append(c.groups, kafkaGroupClient{l.group, l.client})
				if len(c.groups) > 4 {
					evicted = c.groups[0].client
					c.groups = c.groups[1:]
				}
			}
		}
		if evicted != nil {
			delete(c.clients, evicted)
		}
		c.mu.Unlock()
		if evicted != nil {
			evicted.Close()
		}
	})
}

func (c *KafkaClient) operation(parent context.Context, timeout time.Duration) (context.Context, func(), error) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, nil, kgo.ErrClientClosed
	}
	c.operations.Add(1)
	c.mu.Unlock()
	if parent == nil {
		parent = context.Background()
	}
	var ctx context.Context
	var cancel context.CancelFunc
	if timeout == 0 {
		ctx, cancel = context.WithCancel(parent)
	} else {
		ctx, cancel = context.WithTimeout(parent, timeout)
	}
	stop := context.AfterFunc(c.ctx, cancel)
	return ctx, func() { stop(); cancel(); c.operations.Done() }, nil
}
func (c *KafkaClient) Test(parent context.Context) (TestClusterResp, error) {
	ctx, done, e := c.operation(parent, 15*time.Second)
	if e != nil {
		return TestClusterResp{}, e
	}
	defer done()
	start := time.Now()
	req := kmsg.NewPtrMetadataRequest()
	req.Topics = nil
	response, e := req.RequestWith(ctx, c.consumer)
	if e != nil {
		return TestClusterResp{}, kafkaOperationError(e, "Metadata fetch error")
	}
	n := len(response.Brokers)
	return TestClusterResp{Ok: true, LatencyMS: uint64(time.Since(start).Milliseconds()), Message: fmt.Sprintf("connected — %d broker(s)", n), BrokerCount: uint64(n)}, nil
}

func (c *KafkaClient) Close() {
	c.mu.Lock()
	if c.closed {
		done := c.closedDone
		c.mu.Unlock()
		<-done
		return
	}
	c.closed = true
	c.cancel()
	clients := make([]*kgo.Client, 0, len(c.clients))
	for client := range c.clients {
		clients = append(clients, client)
	}
	c.mu.Unlock()
	for _, client := range clients {
		client.Close()
	}
	c.operations.Wait()
	close(c.closedDone)
}

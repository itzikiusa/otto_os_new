package brokers

import (
	"context"
	"github.com/twmb/franz-go/pkg/kgo"
	"hash/crc32"
	"net"
	"reflect"
	"sync"
	"testing"
	"time"
)

func kafkaRuntimeFixture(t *testing.T) *KafkaClient {
	t.Helper()
	c, e := ConnectKafka(KafkaConnSpec{BootstrapServers: "127.0.0.1:1"}, KafkaClientOptions{})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(c.Close)
	return c
}

func TestSourceKafkaRetryBackoffIntegerJitterAndPostJitterCap(t *testing.T) {
	for _, tc := range []struct {
		attempt, jitter int
		want            time.Duration
	}{
		{0, 80, 80 * time.Millisecond}, {1, 120, 120 * time.Millisecond},
		{2, 81, 162 * time.Millisecond}, {3, 99, 396 * time.Millisecond},
		{4, 120, 960 * time.Millisecond}, {5, 80, time.Second},
		{35, 120, time.Second}, {1000000, 80, time.Second},
	} {
		if got := sourceKafkaRetryBackoff(tc.attempt, tc.jitter); got != tc.want {
			t.Fatal(tc, got)
		}
	}
	client := kafkaRuntimeFixture(t)
	backoff := client.consumer.OptValue(kgo.RetryBackoffFn).(func(int) time.Duration)
	for i := 0; i < 64; i++ {
		if got := backoff(1); got < 80*time.Millisecond || got > 120*time.Millisecond || got%time.Millisecond != 0 {
			t.Fatal("source integer jitter differs", got)
		}
	}
}

func TestSourceKafkaTestErrorUsesUpstreamHeadline(t *testing.T) {
	client := kafkaRuntimeFixture(t)
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	_, err := client.Test(ctx)
	want := kafkaCodeError(-185, "Metadata fetch error").Error()
	if err == nil || err.Error() != want {
		t.Fatal(err, want)
	}
}

func TestSourceKafkaCapturedConfig(t *testing.T) {
	u, p := "fixture-user", "fixture-password"
	mechanism := ScramSHA256
	for _, security := range []SecurityProtocol{Plaintext, SSL, SASLPlaintext, SASLSSL} {
		t.Run(string(security), func(t *testing.T) {
			spec := KafkaConnSpec{BootstrapServers: "host:9092", SecurityProtocol: security, SASLMechanism: &mechanism, SASLUsername: &u, SASLPassword: &p, TLSSkipVerify: true}
			got := kafkaSourceConfig(spec)
			want := map[string]string{"bootstrap.servers": "host:9092", "security.protocol": security.Librdkafka(), "client.id": "otto-brokers", "socket.timeout.ms": "10000", "broker.address.family": "v4"}
			if security.UsesTLS() {
				want["enable.ssl.certificate.verification"] = "false"
			}
			if security.UsesSASL() {
				want["sasl.mechanism"] = "SCRAM-SHA-256"
				want["sasl.username"] = u
				want["sasl.password"] = p
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatal("source config differs")
			}
		})
	}
	spec := KafkaConnSpec{SecurityProtocol: SASLPlaintext}
	if kafkaSourceConfig(spec)["sasl.mechanism"] != "PLAIN" {
		t.Fatal("default mechanism")
	}
}

func TestSourceKafkaLazyRolesAndOwnedPools(t *testing.T) {
	c := kafkaRuntimeFixture(t)
	if c.admin != nil || c.producer != nil || c.consumer == nil {
		t.Fatal("lazy roles")
	}
	const n = 12
	var wg sync.WaitGroup
	admins := make(chan *kgo.Client, n)
	producers := make(chan *kgo.Client, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			a, e := c.adminClient()
			if e != nil {
				t.Error(e)
				return
			}
			p, e := c.producerClient()
			if e != nil {
				t.Error(e)
				return
			}
			admins <- a
			producers <- p
		}()
	}
	wg.Wait()
	close(admins)
	close(producers)
	for a := range admins {
		if a != c.admin {
			t.Fatal("duplicate admin")
		}
	}
	for p := range producers {
		if p != c.producer {
			t.Fatal("duplicate producer")
		}
	}
	for _, role := range []*kgo.Client{c.consumer, c.admin, c.producer} {
		if role.OptValue(kgo.ClientID) != "otto-brokers" || role.OptValue(kgo.ConnIdleTimeout) != time.Duration(0) {
			t.Fatal("role config")
		}
		if role.OptValue(kgo.ConsumerGroup) != "" {
			t.Fatal("must never join a real consumer group")
		}
	}
	if c.producer.OptValue(kgo.MaxBufferedBytes) != int64(0) || c.producer.OptValue(kgo.RecordDeliveryTimeout) != 300*time.Second {
		t.Fatal("producer queue/delivery config")
	}
	p1, e := c.leasePeek()
	if e != nil {
		t.Fatal(e)
	}
	p2, e := c.leasePeek()
	if e != nil {
		t.Fatal(e)
	}
	if p1.client == p2.client {
		t.Fatal("concurrent peek shared")
	}
	p1.Close()
	p2.Close()
	p3, e := c.leasePeek()
	if e != nil {
		t.Fatal(e)
	}
	if p3.client != p1.client {
		t.Fatal("idle peek not retained")
	}
	p3.Close()
	for _, group := range []string{"a", "b", "c", "d", "a", "e"} {
		g, e := c.leaseGroup(group)
		if e != nil {
			t.Fatal(e)
		}
		g.Close()
	}
	if len(c.groups) != 4 || c.groups[0].group != "c" || c.groups[3].group != "e" {
		t.Fatal("group LRU", len(c.groups))
	}
	c.Close()
	c.Close()
	if _, e = c.adminClient(); e == nil {
		t.Fatal("accepted after Close")
	}
	if _, e = c.leasePeek(); e == nil {
		t.Fatal("peek after Close")
	}
}

func TestKafkaTransportForcesIPv4AndJoinsCancellation(t *testing.T) {
	called := make(chan string, 1)
	c, e := ConnectKafka(KafkaConnSpec{BootstrapServers: "fixture.invalid:9092"}, KafkaClientOptions{DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		select {
		case called <- network:
		default:
		}
		<-ctx.Done()
		return nil, ctx.Err()
	}})
	if e != nil {
		t.Fatal(e)
	}
	done := make(chan struct{})
	go func() { defer close(done); _, _ = c.Test(context.Background()) }()
	select {
	case network := <-called:
		if network != "tcp4" {
			t.Fatal(network)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no dial")
	}
	c.Close()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Close did not join operation")
	}
}

func TestKafkaSourceConsistentRandomPartitioner(t *testing.T) {
	now := time.Unix(0, 0)
	choice := 0
	p := &sourceKafkaTopicPartitioner{now: func() time.Time { return now }, random: func(n int) int { x := choice % n; choice++; return x }, partition: -1}
	for _, key := range [][]byte{[]byte("fixture"), {0, 255, 1}, []byte("你好")} {
		r := &kgo.Record{Partition: -1, Key: key}
		if !p.RequiresConsistency(r) || p.Partition(r, 7) != int(crc32.ChecksumIEEE(key)%7) {
			t.Fatal("not unsigned IEEE CRC32")
		}
	}
	nilKey := &kgo.Record{Partition: -1}
	emptyKey := &kgo.Record{Partition: -1, Key: []byte{}}
	first := p.Partition(nilKey, 3)
	if p.RequiresConsistency(nilKey) || p.RequiresConsistency(emptyKey) || p.Partition(emptyKey, 3) != first {
		t.Fatal("nil and present empty must share10ms sticky")
	}
	now = now.Add(10 * time.Millisecond)
	if p.Partition(nilKey, 3) == first {
		t.Fatal("expired sticky not refreshed")
	}
	r := &kgo.Record{Partition: 2}
	if !p.RequiresConsistency(r) || p.Partition(r, 3) != 2 {
		t.Fatal("explicit partition")
	}
}

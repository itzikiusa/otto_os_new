package brokers

import (
	"github.com/twmb/franz-go/pkg/kgo"
	"testing"
	"time"
)

// Source librdkafka connections.max.idle.ms defaults to zero (disabled).
// The pinned upstream currently rejects zero; retain this compatibility gate
// until the minimal lifecycle-only upstream patch is reviewed and applied.
func TestKafkaSourceIdleZeroAccepted(t *testing.T) {
	c, e := kgo.NewClient(kgo.SeedBrokers("127.0.0.1:1"), kgo.ConnIdleTimeout(0))
	if e != nil {
		t.Fatal(e)
	}
	c.Close()
	for _, d := range []int64{-1, 1, 99_999_999, 900_000_000_001} {
		c, e := kgo.NewClient(kgo.ConnIdleTimeout(time.Duration(d)))
		if e == nil {
			c.Close()
			t.Fatalf("invalid idle duration accepted: %d", d)
		}
	}
}

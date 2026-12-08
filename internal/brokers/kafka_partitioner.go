package brokers

import (
	"github.com/twmb/franz-go/pkg/kgo"
	"hash/crc32"
	"math/rand/v2"
	"time"
)

type sourceKafkaPartitioner struct{}

func (sourceKafkaPartitioner) ForTopic(string) kgo.TopicPartitioner {
	return &sourceKafkaTopicPartitioner{now: time.Now, random: rand.IntN, partition: -1}
}

type sourceKafkaTopicPartitioner struct {
	now       func() time.Time
	random    func(int) int
	partition int
	until     time.Time
}

func (p *sourceKafkaTopicPartitioner) RequiresConsistency(r *kgo.Record) bool {
	return r.Partition >= 0 || len(r.Key) > 0
}
func (p *sourceKafkaTopicPartitioner) Partition(r *kgo.Record, n int) int {
	if r.Partition >= 0 {
		return int(r.Partition)
	}
	if len(r.Key) > 0 {
		return int(uint64(crc32.ChecksumIEEE(r.Key)) % uint64(n))
	}
	now := p.now()
	if p.partition < 0 || p.partition >= n || !now.Before(p.until) {
		p.partition = p.random(n)
		p.until = now.Add(10 * time.Millisecond)
	}
	return p.partition
}

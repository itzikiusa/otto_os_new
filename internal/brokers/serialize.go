package brokers

import "otto/internal/orderedjson"

func (v ClusterOverview) MarshalJSON() ([]byte, error) {
	o := orderedjson.New()
	o.Set("cluster_id", v.ClusterID)
	o.Set("controller_id", v.ControllerID)
	o.Set("brokers", v.Brokers)
	o.Set("topic_count", v.TopicCount)
	o.Set("internal_topic_count", v.InternalTopicCount)
	o.Set("partition_count", v.PartitionCount)
	o.Set("consumer_group_count", v.ConsumerGroupCount)
	if v.UnderReplicatedPartitions != nil {
		o.Set("under_replicated_partitions", *v.UnderReplicatedPartitions)
	}
	if v.LeadershipImbalance != nil {
		o.Set("leadership_imbalance", *v.LeadershipImbalance)
	}
	return orderedjson.Marshal(o)
}
func (v TopicStats) MarshalJSON() ([]byte, error) {
	o := orderedjson.New()
	o.Set("message_count", v.MessageCount)
	o.Set("cleanup_policy", v.CleanupPolicy)
	if v.MsgPerSec != nil {
		o.Set("msg_per_sec", *v.MsgPerSec)
	} else {
		o.Set("msg_per_sec", nil)
	}
	return orderedjson.Marshal(o)
}
func (v ClusterMetrics) MarshalJSON() ([]byte, error) {
	o := orderedjson.New()
	o.Set("throughput", v.Throughput)
	o.Set("messages_per_sec", v.MessagesPerSec)
	o.Set("total_messages", v.TotalMessages)
	o.Set("brokers", v.Brokers)
	o.Set("prometheus_available", v.PrometheusAvailable)
	o.Set("sampled_at", v.SampledAt)
	return orderedjson.Marshal(o)
}
func (v ThroughputPoint) MarshalJSON() ([]byte, error) {
	o := orderedjson.New()
	o.Set("ts_ms", v.TsMS)
	o.Set("total_messages", v.TotalMessages)
	o.Set("messages_per_sec", v.MessagesPerSec)
	return orderedjson.Marshal(o)
}
func (v BrokerResourceMetrics) MarshalJSON() ([]byte, error) {
	o := orderedjson.New()
	o.Set("instance", v.Instance)
	if v.CPUPercent != nil {
		o.Set("cpu_percent", *v.CPUPercent)
	} else {
		o.Set("cpu_percent", nil)
	}
	if v.MemoryUsedBytes != nil {
		o.Set("memory_used_bytes", *v.MemoryUsedBytes)
	} else {
		o.Set("memory_used_bytes", nil)
	}
	if v.MemoryTotalBytes != nil {
		o.Set("memory_total_bytes", *v.MemoryTotalBytes)
	} else {
		o.Set("memory_total_bytes", nil)
	}
	o.Set("extra", v.Extra)
	return orderedjson.Marshal(o)
}
func (v NamedMetric) MarshalJSON() ([]byte, error) {
	o := orderedjson.New()
	o.Set("name", v.Name)
	o.Set("value", v.Value)
	return orderedjson.Marshal(o)
}

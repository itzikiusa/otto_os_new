// Package native owns the Kafka SDK client and its native operations.
package native

type TestClusterResp struct {
	Ok          bool   `json:"ok"`
	LatencyMS   uint64 `json:"latency_ms"`
	Message     string `json:"message"`
	BrokerCount uint64 `json:"broker_count"`
}

type ClusterOverview struct {
	ClusterID                 *string      `json:"cluster_id"`
	ControllerID              int32        `json:"controller_id"`
	Brokers                   []BrokerNode `json:"brokers"`
	TopicCount                uint64       `json:"topic_count"`
	InternalTopicCount        uint64       `json:"internal_topic_count"`
	PartitionCount            uint64       `json:"partition_count"`
	ConsumerGroupCount        uint64       `json:"consumer_group_count"`
	UnderReplicatedPartitions *uint64      `json:"under_replicated_partitions,omitempty"`
	LeadershipImbalance       *float64     `json:"leadership_imbalance,omitempty"`
}

type BrokerNode struct {
	ID               int32   `json:"id"`
	Host             string  `json:"host"`
	Port             int32   `json:"port"`
	Rack             *string `json:"rack"`
	IsController     bool    `json:"is_controller"`
	PartitionLeaders uint64  `json:"partition_leaders"`
}

type TopicSummary struct {
	Name              string  `json:"name"`
	Partitions        uint64  `json:"partitions"`
	ReplicationFactor uint64  `json:"replication_factor"`
	MessageCount      int64   `json:"message_count"`
	CleanupPolicy     *string `json:"cleanup_policy"`
	Internal          bool    `json:"internal"`
}

type PartitionInfo struct {
	ID           int32   `json:"id"`
	Leader       int32   `json:"leader"`
	Replicas     []int32 `json:"replicas"`
	ISR          []int32 `json:"isr"`
	Low          int64   `json:"low"`
	High         int64   `json:"high"`
	MessageCount int64   `json:"message_count"`
}

type TopicConfigEntry struct {
	Name        string  `json:"name"`
	Value       *string `json:"value"`
	Source      string  `json:"source"`
	IsDefault   bool    `json:"is_default"`
	IsSensitive bool    `json:"is_sensitive"`
	IsReadOnly  bool    `json:"is_read_only"`
}

type CreateTopicReq struct {
	Name              string     `json:"name"`
	Partitions        int32      `json:"partitions"`
	ReplicationFactor int32      `json:"replication_factor"`
	Configs           []ConfigKV `json:"configs"`
	Confirm           bool       `json:"confirm"`
}

type ConfigKV struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type ConsumeReq struct {
	Partition         *int32        `json:"partition"`
	Start             StartPosition `json:"start"`
	Limit             uint64        `json:"limit"`
	MaxWaitMS         *uint64       `json:"max_wait_ms"`
	KeyFilter         *string       `json:"key_filter"`
	ValueFilter       *string       `json:"value_filter"`
	FindFromBeginning bool          `json:"find_from_beginning"`
	Decode            ValueFormat   `json:"decode"`
	Mask              *bool         `json:"mask"`
}

type PartitionRange struct {
	Partition int32 `json:"partition"`
	Low       int64 `json:"low"`
	High      int64 `json:"high"`
}

type MessageHeader struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

type ProduceReq struct {
	Partition   *int32          `json:"partition"`
	Key         *string         `json:"key"`
	Value       string          `json:"value"`
	Headers     []MessageHeader `json:"headers"`
	KeyBase64   bool            `json:"key_base64"`
	ValueBase64 bool            `json:"value_base64"`
	Confirm     bool            `json:"confirm"`
}

type ProduceResp struct {
	Partition int32 `json:"partition"`
	Offset    int64 `json:"offset"`
}

type GroupSummary struct {
	GroupID      string `json:"group_id"`
	State        string `json:"state"`
	ProtocolType string `json:"protocol_type"`
	Members      uint64 `json:"members"`
	TotalLag     *int64 `json:"total_lag"`
	LagPending   bool   `json:"lag_pending"`
}

type GroupDetail struct {
	GroupID      string        `json:"group_id"`
	State        string        `json:"state"`
	ProtocolType string        `json:"protocol_type"`
	Protocol     string        `json:"protocol"`
	Members      []GroupMember `json:"members"`
	Offsets      []GroupOffset `json:"offsets"`
	TotalLag     int64         `json:"total_lag"`
}

type GroupMember struct {
	MemberID    string           `json:"member_id"`
	ClientID    string           `json:"client_id"`
	Host        string           `json:"host"`
	Assignments []TopicPartition `json:"assignments"`
}

type TopicPartition struct {
	Topic     string `json:"topic"`
	Partition int32  `json:"partition"`
}

type GroupOffset struct {
	Topic         string `json:"topic"`
	Partition     int32  `json:"partition"`
	CurrentOffset int64  `json:"current_offset"`
	HighWatermark int64  `json:"high_watermark"`
	Lag           int64  `json:"lag"`
}

type PartitionError struct {
	Topic     string `json:"topic"`
	Partition int32  `json:"partition"`
	Error     string `json:"error"`
}

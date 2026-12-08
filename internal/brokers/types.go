// Package brokers holds the Message Brokers source domain and wire models.
package brokers

import (
	"otto/internal/chronotime"
	"otto/internal/connectionsrepo"
	"otto/internal/sshplan"
)

type Environment = connectionsrepo.Environment
type TunnelConfig sshplan.TunnelConfig

type BrokerCluster struct {
	ID                     string           `json:"id"`
	WorkspaceID            *string          `json:"workspace_id"`
	Name                   string           `json:"name"`
	BootstrapServers       string           `json:"bootstrap_servers"`
	SecurityProtocol       SecurityProtocol `json:"security_protocol"`
	SASLMechanism          *SASLMechanism   `json:"sasl_mechanism"`
	SASLUsername           *string          `json:"sasl_username"`
	HasSASLPassword        bool             `json:"has_sasl_password"`
	TLSSkipVerify          bool             `json:"tls_skip_verify"`
	SchemaRegistryURL      *string          `json:"schema_registry_url"`
	SchemaRegistryUsername *string          `json:"schema_registry_username"`
	HasSRPassword          bool             `json:"has_sr_password"`
	MetricsURL             *string          `json:"metrics_url"`
	Color                  *string          `json:"color"`
	SSH                    *TunnelConfig    `json:"ssh,omitempty"`
	SectionID              *string          `json:"section_id,omitempty"`
	Environment            Environment      `json:"environment"`
	ReadOnly               bool             `json:"read_only"`
	CreatedBy              string           `json:"created_by"`
	CreatedAt              chronotime.Time  `json:"created_at"`
}

type UpsertClusterReq struct {
	Name                   string           `json:"name"`
	BootstrapServers       string           `json:"bootstrap_servers"`
	SecurityProtocol       SecurityProtocol `json:"security_protocol"`
	SASLMechanism          *SASLMechanism   `json:"sasl_mechanism"`
	SASLUsername           *string          `json:"sasl_username"`
	SASLPassword           *string          `json:"sasl_password"`
	TLSSkipVerify          *bool            `json:"tls_skip_verify"`
	SchemaRegistryURL      *string          `json:"schema_registry_url"`
	SchemaRegistryUsername *string          `json:"schema_registry_username"`
	SchemaRegistryPassword *string          `json:"schema_registry_password"`
	MetricsURL             *string          `json:"metrics_url"`
	Color                  *string          `json:"color"`
	SSH                    **TunnelConfig   `json:"ssh"`
	SectionID              **string         `json:"section_id"`
	Environment            *Environment     `json:"environment"`
	ReadOnly               *bool            `json:"read_only"`
}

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

type TopicStats struct {
	MessageCount  int64    `json:"message_count"`
	CleanupPolicy *string  `json:"cleanup_policy"`
	MsgPerSec     *float64 `json:"msg_per_sec"`
}

type BatchStatsReq struct {
	Names []string `json:"names"`
}

type TopicDetail struct {
	Name         string             `json:"name"`
	Internal     bool               `json:"internal"`
	Partitions   []PartitionInfo    `json:"partitions"`
	Configs      []TopicConfigEntry `json:"configs"`
	MessageCount int64              `json:"message_count"`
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

type AlterConfigsReq struct {
	Configs []ConfigKV `json:"configs"`
	Confirm bool       `json:"confirm"`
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

type PartitionStart struct {
	Partition int32 `json:"partition"`
	Offset    int64 `json:"offset"`
}

type ConsumeOpts struct {
	Preview      bool              `json:"preview"`
	StartOffsets *[]PartitionStart `json:"start_offsets"`
	ExactOffsets *[]PartitionStart `json:"exact_offsets"`
}

type ConsumeHTTPReq struct {
	Req  ConsumeReq  `json:"-"`
	Opts ConsumeOpts `json:"-"`
}

type ConsumeResp struct {
	Messages   []KafkaMessage   `json:"messages"`
	Partitions []PartitionRange `json:"partitions"`
	Truncated  bool             `json:"truncated"`
	Masked     bool             `json:"masked,omitempty"`
}

type PartitionRange struct {
	Partition int32 `json:"partition"`
	Low       int64 `json:"low"`
	High      int64 `json:"high"`
}

type KafkaMessage struct {
	Partition   int32           `json:"partition"`
	Offset      int64           `json:"offset"`
	TimestampMS *int64          `json:"timestamp_ms"`
	Key         *DecodedPayload `json:"key"`
	Value       *DecodedPayload `json:"value"`
	Headers     []MessageHeader `json:"headers"`
	SizeBytes   uint64          `json:"size_bytes"`
}

type DecodedPayload struct {
	Format    string  `json:"format"`
	Text      string  `json:"text"`
	SchemaID  *int32  `json:"schema_id,omitempty"`
	RawBase64 *string `json:"raw_base64,omitempty"`
	Truncated bool    `json:"truncated,omitempty"`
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
}

type GroupCatalogEntry struct {
	GroupSummary
	TotalLag   *int64 `json:"total_lag"`
	LagPending bool   `json:"lag_pending"`
}

type GroupCatalogResponse struct {
	Generation uint64              `json:"generation"`
	Seq        uint64              `json:"seq"`
	LagPending bool                `json:"lag_pending"`
	Groups     []GroupCatalogEntry `json:"groups"`
}

type GroupLagDelta struct {
	GroupID    string `json:"group_id"`
	TotalLag   *int64 `json:"total_lag"`
	LagPending bool   `json:"lag_pending"`
}

type GroupLagDeltasResponse struct {
	Generation uint64          `json:"generation"`
	Seq        uint64          `json:"seq"`
	LagPending bool            `json:"lag_pending"`
	Resync     bool            `json:"resync,omitempty"`
	Deltas     []GroupLagDelta `json:"deltas"`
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

type GroupResetReq struct {
	Mode        OffsetResetMode `json:"-"`
	TimestampMS *int64          `json:"timestamp_ms"`
	Topic       *string         `json:"topic"`
	Confirm     bool            `json:"confirm"`
}

type ClusterMetrics struct {
	Throughput          []ThroughputPoint       `json:"throughput"`
	MessagesPerSec      float64                 `json:"messages_per_sec"`
	TotalMessages       int64                   `json:"total_messages"`
	Brokers             []BrokerResourceMetrics `json:"brokers"`
	PrometheusAvailable bool                    `json:"prometheus_available"`
	SampledAt           chronotime.Time         `json:"sampled_at"`
}

type ThroughputPoint struct {
	TsMS           int64   `json:"ts_ms"`
	TotalMessages  int64   `json:"total_messages"`
	MessagesPerSec float64 `json:"messages_per_sec"`
}

type BrokerResourceMetrics struct {
	Instance         string        `json:"instance"`
	CPUPercent       *float64      `json:"cpu_percent"`
	MemoryUsedBytes  *float64      `json:"memory_used_bytes"`
	MemoryTotalBytes *float64      `json:"memory_total_bytes"`
	Extra            []NamedMetric `json:"extra"`
}

type NamedMetric struct {
	Name  string  `json:"name"`
	Value float64 `json:"value"`
}

type SchemaSubject struct {
	Subject    string `json:"subject"`
	Version    int32  `json:"version"`
	ID         int32  `json:"id"`
	SchemaType string `json:"schema_type"`
	Schema     string `json:"schema"`
}

type SchemaVersion struct {
	Version int32 `json:"version"`
}

type SchemaVersionDetail struct {
	Subject    string `json:"subject"`
	Version    int32  `json:"version"`
	ID         int32  `json:"id"`
	SchemaType string `json:"schema_type"`
	Schema     string `json:"schema"`
}

type CompatCheckReq struct {
	Schema     string  `json:"schema"`
	SchemaType *string `json:"schema_type"`
}

type CompatCheckResp struct {
	Compatible bool     `json:"compatible"`
	Messages   []string `json:"messages"`
}

type ReplayTransform struct {
	SetKey    *string    `json:"set_key"`
	AddHeader *[2]string `json:"add_header"`
}

type ReplayReq struct {
	SourceTopic string           `json:"source_topic"`
	TargetTopic string           `json:"target_topic"`
	Selector    ReplaySelector   `json:"selector"`
	Transform   *ReplayTransform `json:"transform"`
	Confirm     bool             `json:"confirm"`
}

type ReplayEvidence struct {
	Partition       int32   `json:"partition"`
	Offset          int64   `json:"offset"`
	KeyPreview      *string `json:"key_preview"`
	TargetPartition int32   `json:"target_partition"`
	TargetOffset    int64   `json:"target_offset"`
}

type ReplayResp struct {
	ReplayID      string           `json:"replay_id"`
	SourceTopic   string           `json:"source_topic"`
	TargetTopic   string           `json:"target_topic"`
	Count         uint64           `json:"count"`
	Evidence      []ReplayEvidence `json:"evidence"`
	Error         *string          `json:"error,omitempty"`
	EvidenceSaved bool             `json:"evidence_saved"`
}

type DryRunPartition struct {
	Topic         string `json:"topic"`
	Partition     int32  `json:"partition"`
	CurrentOffset int64  `json:"current_offset"`
	TargetOffset  int64  `json:"target_offset"`
	LagDelta      int64  `json:"lag_delta"`
}

type DryRunResp struct {
	Warning        *string           `json:"warning,omitempty"`
	Group          string            `json:"group"`
	Partitions     []DryRunPartition `json:"partitions"`
	TotalLagBefore int64             `json:"total_lag_before"`
	TotalLagAfter  int64             `json:"total_lag_after"`
}

type PartitionError struct {
	Topic     string `json:"topic"`
	Partition int32  `json:"partition"`
	Error     string `json:"error"`
}

type LagAlert struct {
	ID        string          `json:"id"`
	ClusterID string          `json:"cluster_id"`
	Topic     string          `json:"topic"`
	GroupName string          `json:"group_name"`
	Threshold int64           `json:"threshold"`
	Enabled   bool            `json:"enabled"`
	CreatedAt chronotime.Time `json:"created_at"`
	BreachLag *int64          `json:"breach_lag,omitempty"`
}

type NewLagAlertReq struct {
	Topic     string `json:"topic"`
	GroupName string `json:"group_name"`
	Threshold int64  `json:"threshold"`
}

func (c BrokerCluster) IsWriteGuarded() bool { return c.ReadOnly || c.Environment.IsProduction() }

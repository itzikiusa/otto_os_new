// Package metrics contains the source AWS CloudWatch catalog and pure shaping
// rules. It performs no provider call, authorization decision, file or cache I/O.
package metrics

import "otto/internal/access"

type Namespace string

const (
	SQS Namespace = "AWS/SQS"
	EC2 Namespace = "AWS/EC2"
	RDS Namespace = "AWS/RDS"
)

func ParseNamespace(s string) (Namespace, bool) {
	n := Namespace(s)
	switch n {
	case SQS, EC2, RDS:
		return n, true
	}
	return "", false
}
func (n Namespace) String() string { return string(n) }
func (n Namespace) Dimension() string {
	switch n {
	case SQS:
		return "QueueName"
	case EC2:
		return "InstanceId"
	case RDS:
		return "DBInstanceIdentifier"
	}
	return ""
}
func (n Namespace) Feature() access.Feature {
	switch n {
	case SQS:
		return access.AwsSqs
	case EC2:
		return access.AwsEc2
	case RDS:
		return access.AwsRds
	}
	return ""
}

type MetricDef struct {
	ID     string `json:"id"`
	Metric string `json:"metric"`
	Stat   string `json:"stat"`
	Unit   Unit   `json:"unit"`
	Label  string `json:"label"`
}

func IsBurstable(kind *string) bool {
	if kind == nil {
		return false
	}
	fam := *kind
	for i, c := range fam {
		if c == '.' {
			fam = fam[:i]
			break
		}
	}
	return fam == "t2" || fam == "t3" || fam == "t3a" || fam == "t4g"
}
func Catalog(ns Namespace, kind *string) []MetricDef {
	source := sqsCatalog
	switch ns {
	case EC2:
		source = ec2Catalog
	case RDS:
		source = rdsCatalog
	}
	out := make([]MetricDef, 0, len(source))
	burst := kind == nil || IsBurstable(kind)
	for _, d := range source {
		if ns == EC2 && !burst && len(d.Metric) >= 9 && d.Metric[:9] == "CPUCredit" {
			continue
		}
		out = append(out, d)
	}
	return out
}

var sqsCatalog = []MetricDef{
	{"messages_sent", "NumberOfMessagesSent", "Sum", Count, "Sent"},
	{"messages_received", "NumberOfMessagesReceived", "Sum", Count, "Received"},
	{"messages_deleted", "NumberOfMessagesDeleted", "Sum", Count, "Deleted"},
	{"empty_receives", "NumberOfEmptyReceives", "Sum", Count, "Empty receives"},
	{"sent_message_size", "SentMessageSize", "Average", Bytes, "Avg message size"},
	{"bytes_in", "SentMessageSize", "Sum", Bytes, "Bytes in"},
	{"oldest_message_age", "ApproximateAgeOfOldestMessage", "Maximum", Seconds, "Age of oldest message"},
	{"messages_visible", "ApproximateNumberOfMessagesVisible", "Average", Count, "Visible"},
	{"messages_not_visible", "ApproximateNumberOfMessagesNotVisible", "Average", Count, "In flight"},
	{"messages_delayed", "ApproximateNumberOfMessagesDelayed", "Average", Count, "Delayed"},
}

var ec2Catalog = []MetricDef{
	{"cpu", "CPUUtilization", "Average", Percent, "CPU"},
	{"network_in", "NetworkIn", "Sum", Bytes, "Network in"},
	{"network_out", "NetworkOut", "Sum", Bytes, "Network out"},
	{"packets_in", "NetworkPacketsIn", "Sum", Count, "Packets in"},
	{"packets_out", "NetworkPacketsOut", "Sum", Count, "Packets out"},
	{"disk_read_bytes", "DiskReadBytes", "Sum", Bytes, "Disk read"},
	{"disk_write_bytes", "DiskWriteBytes", "Sum", Bytes, "Disk write"},
	{"disk_read_ops", "DiskReadOps", "Sum", Count, "Disk read ops"},
	{"disk_write_ops", "DiskWriteOps", "Sum", Count, "Disk write ops"},
	{"status_check_failed", "StatusCheckFailed", "Maximum", Count, "Status check failed"},
	{"cpu_credit_balance", "CPUCreditBalance", "Average", Count, "CPU credit balance"},
	{"cpu_credit_usage", "CPUCreditUsage", "Sum", Count, "CPU credit usage"},
}

var rdsCatalog = []MetricDef{
	{"cpu", "CPUUtilization", "Average", Percent, "CPU"},
	{"connections", "DatabaseConnections", "Average", Count, "Connections"},
	{"freeable_memory", "FreeableMemory", "Average", Bytes, "Freeable memory"},
	{"free_storage", "FreeStorageSpace", "Average", Bytes, "Free storage"},
	{"read_iops", "ReadIOPS", "Average", CountPerSec, "Read IOPS"},
	{"write_iops", "WriteIOPS", "Average", CountPerSec, "Write IOPS"},
	{"read_latency", "ReadLatency", "Average", Seconds, "Read latency"},
	{"write_latency", "WriteLatency", "Average", Seconds, "Write latency"},
	{"read_throughput", "ReadThroughput", "Average", BytesPerSec, "Read throughput"},
	{"write_throughput", "WriteThroughput", "Average", BytesPerSec, "Write throughput"},
	{"network_rx", "NetworkReceiveThroughput", "Average", BytesPerSec, "Network receive"},
	{"network_tx", "NetworkTransmitThroughput", "Average", BytesPerSec, "Network transmit"},
	{"swap_usage", "SwapUsage", "Average", Bytes, "Swap usage"},
	{"disk_queue_depth", "DiskQueueDepth", "Average", Count, "Disk queue depth"},
	{"burst_balance", "BurstBalance", "Average", Percent, "Burst balance"},
}

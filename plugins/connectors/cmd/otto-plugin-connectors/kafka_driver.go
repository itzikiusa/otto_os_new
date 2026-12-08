package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"sync"

	"github.com/itzikiusa/otto-plugin-connectors/internal/core"
	"github.com/itzikiusa/otto-plugin-connectors/internal/kafka/native"
	"github.com/itzikiusa/otto-plugin-connectors/internal/workertelemetry"
)

const (
	kafkaWorkerConcurrency = 16
	kafkaReadResponseLimit = 64 * 1024 * 1024
)

type kafkaWorkerConfig struct {
	BootstrapServers string                  `json:"bootstrap_servers"`
	SecurityProtocol native.SecurityProtocol `json:"security_protocol"`
	SASLMechanism    *native.SASLMechanism   `json:"sasl_mechanism"`
	SASLUsername     *string                 `json:"sasl_username"`
	SASLPassword     *string                 `json:"sasl_password"`
	TLSSkipVerify    bool                    `json:"tls_skip_verify"`
}

func (cfg *kafkaWorkerConfig) connect() (*native.KafkaClient, error) {
	if cfg == nil || cfg.BootstrapServers == "" {
		return nil, core.Error{Kind: core.Invalid, Detail: "missing resolved Kafka connection"}
	}
	return native.ConnectKafka(native.KafkaConnSpec(*cfg), native.KafkaClientOptions{})
}

type kafkaWorkerRequest struct {
	Version          int                          `json:"version"`
	ID               uint64                       `json:"id"`
	Operation        string                       `json:"operation"`
	Config           *kafkaWorkerConfig           `json:"config"`
	Topic            string                       `json:"topic"`
	Topics           []string                     `json:"topics"`
	Group            string                       `json:"group"`
	Groups           []string                     `json:"groups"`
	Partitions       []native.TopicPartition      `json:"partitions"`
	Consume          *kafkaWorkerConsume          `json:"consume"`
	ExactOffsets     []native.PartitionStart      `json:"exact_offsets"`
	Produce          *native.ProduceReq           `json:"produce"`
	CreateTopic      *native.CreateTopicReq       `json:"create_topic"`
	Configs          []native.ConfigKV            `json:"configs"`
	ResetMode        *native.OffsetResetMode      `json:"reset_mode"`
	TimestampMS      *int64                       `json:"timestamp_ms"`
	Positions        []kafkaWorkerPartitionOffset `json:"positions"`
	WantCapabilities bool                         `json:"want_capabilities"`
	Telemetry        json.RawMessage              `json:"telemetry"`
}

type kafkaWorkerCapabilities struct {
	Produce           bool `json:"produce"`
	TopicAdmin        bool `json:"topic_admin"`
	GroupOffsetReset  bool `json:"group_offset_reset"`
	EvaluateLagAlerts bool `json:"evaluate_lag_alerts"`
	WarmTopicAdmin    bool `json:"warm_topic_admin"`
	ReplayRange       bool `json:"replay_range"`
}

type kafkaWorkerResetResult struct {
	Failure         *redisError             `json:"failure,omitempty"`
	PartitionErrors []native.PartitionError `json:"partition_errors,omitempty"`
}

type kafkaWorkerConfigEdit struct {
	Outcome string                    `json:"outcome"`
	Configs []native.TopicConfigEntry `json:"configs"`
}

type kafkaWorkerConsume struct {
	Query        native.ConsumeReq       `json:"query"`
	StartOffsets []native.PartitionStart `json:"start_offsets"`
}

type kafkaWorkerPartitionOffset struct {
	native.TopicPartition
	Offset int64 `json:"offset"`
}

type kafkaWorkerWatermark struct {
	native.TopicPartition
	Low  int64 `json:"low"`
	High int64 `json:"high"`
}

func runKafkaRequest(ctx context.Context, client *native.KafkaClient, req kafkaWorkerRequest) (any, error) {
	switch req.Operation {
	case "test":
		return client.Test(ctx)
	case "overview":
		return client.Overview(ctx)
	case "list_topics":
		return client.ListTopics(ctx)
	case "topic_partitions":
		partitions, count, err := client.TopicPartitions(ctx, req.Topic)
		return [2]any{partitions, count}, err
	case "topic_configs":
		return client.TopicConfigs(ctx, req.Topic)
	case "topic_message_count":
		return client.TopicMessageCount(ctx, req.Topic)
	case "topics_message_counts":
		return client.TopicsMessageCounts(ctx, req.Topics)
	case "topics_cleanup_policy":
		return client.TopicsCleanupPolicy(ctx, req.Topics), nil
	case "total_messages":
		return client.TotalMessages(ctx)
	case "list_groups":
		return client.ListGroups(ctx)
	case "describe_group":
		return client.DescribeGroup(ctx, req.Group)
	case "resolve_group_offsets":
		if req.ResetMode == nil {
			return nil, core.Error{Kind: core.Invalid, Detail: "missing Kafka offset reset mode"}
		}
		positions, err := client.ResolveOffsetsBatch(ctx, req.Partitions, *req.ResetMode, req.TimestampMS)
		if err != nil {
			return nil, err
		}
		output := make([]kafkaWorkerPartitionOffset, 0, len(positions))
		for _, part := range req.Partitions {
			output = append(output, kafkaWorkerPartitionOffset{TopicPartition: part, Offset: positions[part]})
		}
		return output, nil
	case "commit_group_offsets":
		positions := make(map[native.TopicPartition]int64, len(req.Positions))
		for _, position := range req.Positions {
			positions[position.TopicPartition] = position.Offset
		}
		failure := client.ResetOffsets(ctx, req.Group, positions)
		if failure == nil {
			return kafkaWorkerResetResult{}, nil
		}
		problem := redisProblem(failure.Error)
		return kafkaWorkerResetResult{Failure: &problem, PartitionErrors: failure.PartitionErrors}, nil
	case "lag_partitions":
		return client.LagPartitions(ctx)
	case "evaluate_lag_alerts":
		return client.EvaluateLagAlerts(ctx, req.Groups)
	case "group_committed_offsets":
		offsets, err := client.GroupCommittedOffsets(ctx, req.Group, req.Partitions)
		output := make([]kafkaWorkerPartitionOffset, 0, len(offsets))
		for part, offset := range offsets {
			output = append(output, kafkaWorkerPartitionOffset{TopicPartition: part, Offset: offset})
		}
		sort.Slice(output, func(i, j int) bool {
			a, b := output[i].TopicPartition, output[j].TopicPartition
			return a.Topic < b.Topic || a.Topic == b.Topic && a.Partition < b.Partition
		})
		return output, err
	case "batch_watermarks":
		watermarks := client.BatchWatermarks(ctx, req.Partitions)
		output := make([]kafkaWorkerWatermark, 0, len(watermarks))
		for _, part := range req.Partitions {
			if mark, ok := watermarks[part]; ok {
				output = append(output, kafkaWorkerWatermark{TopicPartition: part, Low: mark.Low, High: mark.High})
			}
		}
		return output, ctx.Err()
	case "consume_raw", "consume_replay_range":
		if req.Topic == "" || req.Consume == nil || (req.Consume.Query.ValueFilter != nil && *req.Consume.Query.ValueFilter != "") {
			return nil, core.Error{Kind: core.Invalid, Detail: "missing or unsupported Kafka raw read"}
		}
		var starts map[int32]int64
		if req.Consume.StartOffsets != nil {
			starts = make(map[int32]int64, len(req.Consume.StartOffsets))
			for _, offset := range req.Consume.StartOffsets {
				starts[offset.Partition] = offset.Offset
			}
		}
		query := req.Consume.Query
		if query.MaxWaitMS != nil && *query.MaxWaitMS > 30_000 {
			bounded := uint64(30_000)
			query.MaxWaitMS = &bounded
		}
		if req.Operation == "consume_replay_range" {
			if starts != nil {
				return nil, core.Error{Kind: core.Invalid, Detail: "Kafka replay range requires one seek"}
			}
			return client.ConsumeReplayRange(ctx, req.Topic, query)
		}
		budget := native.MaxConsumeBytes
		return client.ConsumeRawFrom(ctx, req.Topic, query, starts, &budget)
	case "consume_exact":
		if req.Topic == "" || req.ExactOffsets == nil {
			return nil, core.Error{Kind: core.Invalid, Detail: "missing resolved Kafka exact read"}
		}
		return client.ConsumeExact(ctx, req.Topic, req.ExactOffsets)
	case "produce":
		if req.Topic == "" || req.Produce == nil {
			return nil, core.Error{Kind: core.Invalid, Detail: "missing resolved Kafka produce request"}
		}
		return client.Produce(ctx, req.Topic, *req.Produce)
	case "create_topic":
		if req.CreateTopic == nil {
			return nil, core.Error{Kind: core.Invalid, Detail: "missing Kafka topic creation request"}
		}
		err := client.CreateTopic(ctx, *req.CreateTopic)
		return err == nil, err
	case "warm_topic_admin":
		err := client.WarmTopicAdmin(ctx)
		return err == nil, err
	case "delete_topic":
		err := client.DeleteTopic(ctx, req.Topic)
		return err == nil, err
	case "alter_topic_configs":
		if err := client.AlterTopicConfigs(ctx, req.Topic, req.Configs); err != nil {
			if errors.Is(err, native.ErrUnknownTopicBeforeWrite) {
				return kafkaWorkerConfigEdit{Outcome: "unknown_topic_before_write"}, nil
			}
			return nil, err
		}
		configs, err := client.TopicConfigs(ctx, req.Topic)
		return kafkaWorkerConfigEdit{Outcome: "applied", Configs: configs}, err
	default:
		return nil, core.Error{Kind: core.Invalid, Detail: "invalid Kafka worker operation"}
	}
}

func serveKafkaDriver(input io.Reader, output io.Writer) error {
	// One resolved saved-profile revision owns this process and the SDK client.
	// Subsequent messages carry only the operation and its request arguments.
	var client *native.KafkaClient
	var requests, writer sync.Mutex
	var jobs sync.WaitGroup
	var writeErr error
	pending := make(map[uint64]context.CancelFunc)

	send := func(reply redisResponse, limit int) {
		frame, err := json.Marshal(reply)
		if err != nil || len(frame) >= limit {
			problem := redisError{Code: "payload_too_large", Detail: "Kafka worker response exceeds transport limit"}
			frame, _ = json.Marshal(redisResponse{Version: protocolVersion, ID: reply.ID, Error: &problem})
		}
		writer.Lock()
		defer writer.Unlock()
		if writeErr == nil {
			_, writeErr = output.Write(append(frame, '\n'))
		}
	}
	sendProblem := func(id uint64, code, detail string) {
		send(redisResponse{Version: protocolVersion, ID: id, Error: &redisError{Code: code, Detail: detail}}, maxFrame)
	}

	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 4096), maxFrame)
	var protocolErr error
	for scanner.Scan() {
		var req kafkaWorkerRequest
		if err := json.Unmarshal(scanner.Bytes(), &req); err != nil || req.Version != protocolVersion || req.ID == 0 {
			protocolErr = errors.New("invalid Kafka worker frame")
			break
		}
		requests.Lock()
		active := pending[req.ID]
		if req.Operation == "cancel" {
			requests.Unlock()
			if active != nil {
				active()
			}
			continue
		}
		if active != nil {
			requests.Unlock()
			protocolErr = errors.New("duplicate Kafka worker request")
			break
		}
		if req.Operation == "configure" {
			requests.Unlock()
			if client != nil {
				sendProblem(req.ID, "invalid", "Kafka worker already configured")
				continue
			}
			var err error
			invocation := workertelemetry.Start(req.Telemetry)
			client, err = req.Config.connect()
			reply := redisResponse{Version: protocolVersion, ID: req.ID, Output: true, Telemetry: invocation.Finish(err == nil)}
			if req.WantCapabilities {
				reply.Output = kafkaWorkerCapabilities{
					Produce: true, TopicAdmin: true, GroupOffsetReset: true, WarmTopicAdmin: true,
					ReplayRange: true, EvaluateLagAlerts: true,
				}
			}
			if err != nil {
				problem := redisProblem(err)
				reply.Output, reply.Error = nil, &problem
			}
			send(reply, maxFrame)
			continue
		}
		if client == nil || req.Config != nil {
			requests.Unlock()
			sendProblem(req.ID, "invalid", "Kafka worker requires one resolved connection")
			continue
		}
		if len(pending) >= kafkaWorkerConcurrency {
			requests.Unlock()
			sendProblem(req.ID, "upstream", "Kafka worker is busy")
			continue
		}
		ctx, cancel := context.WithCancel(context.Background())
		pending[req.ID] = cancel
		requests.Unlock()
		jobs.Go(func() {
			defer cancel()
			invocation := workertelemetry.Start(req.Telemetry)
			result, err := runKafkaRequest(ctx, client, req)
			if ctx.Err() != nil {
				err = core.Error{Kind: core.Upstream, Detail: "Kafka worker operation cancelled"}
			}
			reply := redisResponse{Version: protocolVersion, ID: req.ID, Output: result, Telemetry: invocation.Finish(err == nil)}
			if err != nil {
				problem := redisProblem(err)
				reply.Output, reply.Error = nil, &problem
			}
			requests.Lock()
			delete(pending, req.ID)
			requests.Unlock()
			limit := maxFrame
			if req.Operation == "consume_raw" || req.Operation == "consume_exact" || req.Operation == "consume_replay_range" {
				// The raw byte budget is unchanged. JSON adds base64 and metadata.
				limit = kafkaReadResponseLimit
			}
			send(reply, limit)
		})
	}
	requests.Lock()
	for _, cancel := range pending {
		cancel()
	}
	requests.Unlock()
	if client != nil {
		client.Close()
	}
	jobs.Wait()
	return errors.Join(protocolErr, scanner.Err(), writeErr)
}

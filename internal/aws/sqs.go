package aws

import (
	"context"
	"encoding/json"
	"fmt"
	"otto/internal/auth"
	"otto/internal/core"
	"strconv"
	"strings"
	"unicode"
)

type SQSQueue struct {
	URL  string `json:"url"`
	Name string `json:"name"`
	FIFO bool   `json:"fifo"`
}
type QueuesResponse struct {
	Queues []SQSQueue `json:"queues"`
}
type AttributesResponse struct {
	Attributes       map[string]any `json:"attributes"`
	ApproxMessages   uint64         `json:"approx_messages"`
	ApproxNotVisible uint64         `json:"approx_not_visible"`
	ApproxDelayed    uint64         `json:"approx_delayed"`
	DLQTargetARN     *string        `json:"dlq_target_arn,omitempty"`
}
type SQSMessage struct {
	MessageID         string  `json:"message_id"`
	ReceiptHandle     string  `json:"receipt_handle"`
	Body              string  `json:"body"`
	Attributes        any     `json:"attributes"`
	MessageAttributes any     `json:"message_attributes"`
	MD5               *string `json:"md5"`
}
type PeekResponse struct {
	Messages []SQSMessage `json:"messages"`
}
type QueuesQuery struct {
	Prefix *string `json:"prefix"`
	Region *string `json:"region"`
}
type PeekRequest struct {
	URL               string  `json:"url"`
	Max               *uint8  `json:"max"`
	VisibilityTimeout *uint32 `json:"visibility_timeout"`
}
type SendRequest struct {
	URL               string  `json:"url"`
	Body              string  `json:"body"`
	DelaySeconds      *uint32 `json:"delay_seconds"`
	GroupID           *string `json:"group_id"`
	DedupID           *string `json:"dedup_id"`
	MessageAttributes any     `json:"message_attributes"`
}
type SendResponse struct {
	MessageID string `json:"message_id"`
}
type DeleteMessageRequest struct {
	URL           string  `json:"url"`
	ReceiptHandle string  `json:"receipt_handle"`
	ConfirmName   *string `json:"confirm_name"`
}
type PurgeRequest struct {
	URL         string `json:"url"`
	ConfirmName string `json:"confirm_name"`
}
type RedriveRequest struct {
	SourceARN      string  `json:"source_arn"`
	DestinationARN *string `json:"destination_arn"`
	ConfirmName    *string `json:"confirm_name"`
}
type RedriveResponse struct {
	TaskHandle string `json:"task_handle"`
}

const SQSPeekOperation = "sqs_receive"

func QueueName(url string) string {
	parts := strings.Split(strings.TrimRight(url, "/"), "/")
	return parts[len(parts)-1]
}
func NormalizeQueues(v any) []SQSQueue {
	out := []SQSQueue{}
	for _, value := range array(mapField(v, "QueueUrls")) {
		if url, ok := value.(string); ok {
			name := QueueName(url)
			out = append(out, SQSQueue{url, name, strings.HasSuffix(name, ".fifo")})
		}
	}
	return out
}
func NormalizeQueueAttributes(v any) AttributesResponse {
	attrs, ok := mapField(v, "Attributes").(map[string]any)
	if !ok {
		attrs = map[string]any{}
	}
	u64 := func(key string) uint64 {
		s, ok := attrs[key].(string)
		if !ok {
			return 0
		}
		if strings.HasPrefix(s, "+") {
			s = s[1:]
		}
		n, e := strconv.ParseUint(s, 10, 64)
		if e != nil {
			return 0
		}
		return n
	}
	var dlq *string
	if raw, ok := attrs["RedrivePolicy"].(string); ok {
		if parsed, e := ParseStdout(raw); e == nil {
			if arn, ok := text(parsed, "deadLetterTargetArn"); ok {
				dlq = &arn
			}
		}
	}
	return AttributesResponse{attrs, u64("ApproximateNumberOfMessages"), u64("ApproximateNumberOfMessagesNotVisible"), u64("ApproximateNumberOfMessagesDelayed"), dlq}
}
func NormalizeMessages(v any) []SQSMessage {
	out := []SQSMessage{}
	for _, m := range array(mapField(v, "Messages")) {
		id, ok := text(m, "MessageId")
		if !ok {
			continue
		}
		receipt, _ := text(m, "ReceiptHandle")
		body, _ := text(m, "Body")
		attrs, msgAttrs := any(map[string]any{}), any(map[string]any{})
		if obj, ok := m.(map[string]any); ok {
			if v, ok := obj["Attributes"]; ok {
				attrs = v
			}
			if v, ok := obj["MessageAttributes"]; ok {
				msgAttrs = v
			}
		}
		var md5 *string
		if s, ok := text(m, "MD5OfBody"); ok {
			md5 = &s
		}
		out = append(out, SQSMessage{id, receipt, body, attrs, msgAttrs, md5})
	}
	return out
}
func ValidateQueueURL(url string) error {
	if !(strings.HasPrefix(url, "https://") || strings.HasPrefix(url, "http://")) || len(url) > 2048 || strings.ContainsFunc(url, unicode.IsSpace) {
		return invalid("queue url must be an http(s) URL")
	}
	return nil
}
func ValidateQueueARN(arn string) error {
	if !strings.HasPrefix(arn, "arn:") || len(arn) > 2048 || strings.ContainsFunc(arn, unicode.IsSpace) {
		return invalid(fmt.Sprintf("invalid ARN '%s'", arn))
	}
	return nil
}
func PeekArgs(req PeekRequest) ([]string, error) {
	if e := ValidateQueueURL(req.URL); e != nil {
		return nil, e
	}
	max := uint8(10)
	if req.Max != nil {
		max = *req.Max
	}
	if max < 1 {
		max = 1
	}
	if max > 10 {
		max = 10
	}
	return []string{"sqs", "receive-message", "--queue-url", req.URL, "--max-number-of-messages", strconv.Itoa(int(max)), "--visibility-timeout", "0", "--wait-time-seconds", "1", "--attribute-names", "All", "--message-attribute-names", "All"}, nil
}
func (s *Service) ListQueues(ctx context.Context, a AccountRow, q QueuesQuery) (QueuesResponse, error) {
	args := []string{"sqs", "list-queues"}
	if q.Prefix != nil && *q.Prefix != "" {
		args = append(args, "--queue-name-prefix", *q.Prefix)
	}
	v, e := s.RunJSON(ctx, a, q.Region, args)
	if e != nil {
		return QueuesResponse{}, e
	}
	return QueuesResponse{NormalizeQueues(v)}, nil
}
func (s *Service) QueueAttributes(ctx context.Context, a AccountRow, url string, region *string) (AttributesResponse, error) {
	if e := ValidateQueueURL(url); e != nil {
		return AttributesResponse{}, e
	}
	v, e := s.RunJSON(ctx, a, region, []string{"sqs", "get-queue-attributes", "--queue-url", url, "--attribute-names", "All"})
	if e != nil {
		return AttributesResponse{}, e
	}
	return NormalizeQueueAttributes(v), nil
}
func (s *Service) PeekQueue(ctx context.Context, a AccountRow, req PeekRequest, region *string) (PeekResponse, error) {
	args, e := PeekArgs(req)
	if e != nil {
		return PeekResponse{}, e
	}
	v, e := s.RunJSON(ctx, a, region, args)
	if e != nil {
		return PeekResponse{}, e
	}
	return PeekResponse{NormalizeMessages(v)}, nil
}
func (s *Service) SendQueue(ctx context.Context, a AccountRow, req SendRequest, region *string) (SendResponse, error) {
	if e := ValidateQueueURL(req.URL); e != nil {
		return SendResponse{}, e
	}
	if len(req.Body) == 0 || len(req.Body) > 256*1024 {
		return SendResponse{}, invalid("message body must be 1 byte .. 256 KiB")
	}
	args := []string{"sqs", "send-message", "--queue-url", req.URL, "--message-body", req.Body}
	if req.DelaySeconds != nil {
		delay := *req.DelaySeconds
		if delay > 900 {
			delay = 900
		}
		args = append(args, "--delay-seconds", strconv.FormatUint(uint64(delay), 10))
	}
	if req.GroupID != nil && *req.GroupID != "" {
		args = append(args, "--message-group-id", *req.GroupID)
	}
	if req.DedupID != nil && *req.DedupID != "" {
		args = append(args, "--message-deduplication-id", *req.DedupID)
	}
	if attrs, ok := req.MessageAttributes.(map[string]any); ok && len(attrs) > 0 {
		b, e := json.Marshal(attrs)
		if e != nil {
			return SendResponse{}, internal(e)
		}
		args = append(args, "--message-attributes", string(b))
	}
	v, e := s.RunJSON(ctx, a, region, args)
	if e != nil {
		return SendResponse{}, e
	}
	id, ok := text(v, "MessageId")
	if !ok {
		return SendResponse{}, core.Error{Kind: core.Upstream, Detail: "send-message returned no MessageId"}
	}
	return SendResponse{id}, nil
}
func checkSQSProdConfirmation(ctx context.Context, env Environment, confirmName *string, name, action string) error {
	if !env.IsProduction() {
		return nil
	}
	if confirmName == nil || strings.TrimSpace(*confirmName) != name {
		return invalid(fmt.Sprintf("this is a production account — confirm_name must equal the queue name '%s' to %s", name, action))
	}
	return requireSQSPersonConfirmation(ctx, fmt.Sprintf("%s on queue %s", action, name))
}

func requireSQSPersonConfirmation(ctx context.Context, action string) error {
	if auth.RequestIsAgent(ctx) {
		return core.Error{Kind: core.Forbidden, Detail: fmt.Sprintf("an agent session's credential cannot confirm %s — a person signed in to Otto must run it", action)}
	}
	return nil
}

func (s *Service) DeleteQueueMessage(ctx context.Context, a AccountRow, req DeleteMessageRequest, region *string) error {
	if e := ValidateQueueURL(req.URL); e != nil {
		return e
	}
	if req.ReceiptHandle == "" {
		return invalid("receipt_handle is required")
	}
	if e := checkSQSProdConfirmation(ctx, a.Environment, req.ConfirmName, QueueName(req.URL), "delete a message"); e != nil {
		return e
	}
	_, e := s.Run(ctx, a, region, []string{"sqs", "delete-message", "--queue-url", req.URL, "--receipt-handle", req.ReceiptHandle})
	return e
}
func (s *Service) PurgeQueue(ctx context.Context, a AccountRow, req PurgeRequest, region *string) error {
	if e := ValidateQueueURL(req.URL); e != nil {
		return e
	}
	name := QueueName(req.URL)
	if req.ConfirmName != name {
		return invalid(fmt.Sprintf("confirm_name must equal the queue name '%s'", name))
	}
	if e := requireSQSPersonConfirmation(ctx, "purging queue "+name); e != nil {
		return e
	}
	_, e := s.Run(ctx, a, region, []string{"sqs", "purge-queue", "--queue-url", req.URL})
	return e
}
func (s *Service) RedriveQueue(ctx context.Context, a AccountRow, req RedriveRequest, region *string) (RedriveResponse, error) {
	if e := ValidateQueueARN(req.SourceARN); e != nil {
		return RedriveResponse{}, e
	}
	name := req.SourceARN[strings.LastIndexByte(req.SourceARN, ':')+1:]
	if e := checkSQSProdConfirmation(ctx, a.Environment, req.ConfirmName, name, "redrive"); e != nil {
		return RedriveResponse{}, e
	}
	args := []string{"sqs", "start-message-move-task", "--source-arn", req.SourceARN}
	if req.DestinationARN != nil && *req.DestinationARN != "" {
		if e := ValidateQueueARN(*req.DestinationARN); e != nil {
			return RedriveResponse{}, e
		}
		args = append(args, "--destination-arn", *req.DestinationARN)
	}
	v, e := s.RunJSON(ctx, a, region, args)
	if e != nil {
		return RedriveResponse{}, e
	}
	handle, ok := text(v, "TaskHandle")
	if !ok {
		return RedriveResponse{}, core.Error{Kind: core.Upstream, Detail: "start-message-move-task returned no TaskHandle"}
	}
	return RedriveResponse{handle}, nil
}

package aws

import (
	"context"
	"os"
	"otto/internal/auth"
	"strings"
	"testing"
)

func TestSourceSQSNormalizersValidatorsAndPinnedPeek(t *testing.T) {
	v, _ := ParseStdout(`{"QueueUrls":["https://sqs.us-east-1.amazonaws.com/1/orders","https://sqs.us-east-1.amazonaws.com/1/dlq.fifo"]}`)
	q := NormalizeQueues(v)
	if len(q) != 2 || q[0].Name != "orders" || !q[1].FIFO {
		t.Fatal(q)
	}
	v, _ = ParseStdout(`{"Attributes":{"ApproximateNumberOfMessages":"12","ApproximateNumberOfMessagesNotVisible":"3","ApproximateNumberOfMessagesDelayed":"bad","RedrivePolicy":"{\"deadLetterTargetArn\":\"arn:private\"}"}}`)
	a := NormalizeQueueAttributes(v)
	if a.ApproxMessages != 12 || a.ApproxNotVisible != 3 || a.ApproxDelayed != 0 || a.DLQTargetARN == nil || *a.DLQTargetARN != "arn:private" {
		t.Fatal(a)
	}
	v, _ = ParseStdout(`{"Messages":[{"MessageId":"m1","Body":"{\"a\":1}","Attributes":{"SentTimestamp":"1700000000000"}},{"Body":"missing id"}]}`)
	messages := NormalizeMessages(v)
	if len(messages) != 1 || messages[0].Body != "{\"a\":1}" || messages[0].ReceiptHandle != "" {
		t.Fatal(messages)
	}
	for _, url := range []string{"sqs.us-east-1.amazonaws.com/1/q", "https://x y"} {
		if ValidateQueueURL(url) == nil {
			t.Fatal(url)
		}
	}
	if ValidateQueueARN("q") == nil || QueueName("https://x/1/q/") != "q" {
		t.Fatal("queue validation")
	}
	max := uint8(99)
	visibility := uint32(43200)
	args, e := PeekArgs(PeekRequest{URL: "https://private/q", Max: &max, VisibilityTimeout: &visibility})
	if e != nil {
		t.Fatal(e)
	}
	joined := strings.Join(args, " ")
	if !strings.Contains(joined, "--visibility-timeout 0") || !strings.Contains(joined, "--max-number-of-messages 10") || strings.Contains(joined, "43200") {
		t.Fatal(args)
	}
}
func TestSourceSQSRealCLICallsAndDestructiveConfirmation(t *testing.T) {
	s, root, _, _ := serviceFixture(t)
	ctx := context.Background()
	a, e := s.Create(ctx, root.ID, UpsertAccountRequest{Name: ptr("keys"), AuthMode: ptr(AccessKeys), AccessKeyID: ptr("A"), SecretAccessKey: ptr("private")})
	if e != nil {
		t.Fatal(e)
	}
	row, e := s.Repo.Get(ctx, a.ID)
	if e != nil {
		t.Fatal(e)
	}
	bin, _ := s.binary()
	script := `#!/bin/sh
case "$2" in
 list-queues) printf '{"QueueUrls":["https://private/q"]}' ;;
 get-queue-attributes) printf '{"Attributes":{"ApproximateNumberOfMessages":"1"}}' ;;
 receive-message) printf '{"Messages":[{"MessageId":"m"}]}' ;;
 send-message) printf '{"MessageId":"sent"}' ;;
 start-message-move-task) printf '{"TaskHandle":"task"}' ;;
 *) printf '{}' ;;
esac
`
	if e := os.WriteFile(bin, []byte(script), 0700); e != nil {
		t.Fatal(e)
	}
	if q, e := s.ListQueues(ctx, row, QueuesQuery{}); e != nil || len(q.Queues) != 1 {
		t.Fatal(q, e)
	}
	if attrs, e := s.QueueAttributes(ctx, row, "https://private/q", nil); e != nil || attrs.ApproxMessages != 1 {
		t.Fatal(attrs, e)
	}
	if messages, e := s.PeekQueue(ctx, row, PeekRequest{URL: "https://private/q"}, nil); e != nil || len(messages.Messages) != 1 {
		t.Fatal(messages, e)
	}
	delay := uint32(999)
	if sent, e := s.SendQueue(ctx, row, SendRequest{URL: "https://private/q", Body: "private-body", DelaySeconds: &delay}, nil); e != nil || sent.MessageID != "sent" {
		t.Fatal(sent, e)
	}
	if _, e := s.SendQueue(ctx, row, SendRequest{URL: "https://private/q", Body: ""}, nil); e == nil {
		t.Fatal("empty message")
	}
	if e := s.PurgeQueue(ctx, row, PurgeRequest{URL: "https://private/q", ConfirmName: "wrong"}, nil); e == nil {
		t.Fatal("purge unconfirmed")
	}
	person := auth.WithRequestCredential(ctx, auth.RequestCredential{})
	if e := s.PurgeQueue(ctx, row, PurgeRequest{URL: "https://private/q", ConfirmName: "q"}, nil); e == nil {
		t.Fatal("purge without person credential provenance")
	}
	if e := s.PurgeQueue(person, row, PurgeRequest{URL: "https://private/q", ConfirmName: "q"}, nil); e != nil {
		t.Fatal(e)
	}
	if e := s.DeleteQueueMessage(ctx, row, DeleteMessageRequest{URL: "https://private/q", ReceiptHandle: "r"}, nil); e != nil {
		t.Fatal(e)
	}
	if response, e := s.RedriveQueue(ctx, row, RedriveRequest{SourceARN: "arn:source", DestinationARN: ptr("arn:destination")}, nil); e != nil || response.TaskHandle != "task" {
		t.Fatal(response, e)
	}
}

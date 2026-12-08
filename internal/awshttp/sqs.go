package awshttp

import (
	"net/http"
	"otto/internal/auth"
	"otto/internal/aws"
	"otto/internal/httpjson"
)

var peekSchema = httpjson.Schema{Name: "PeekReq", Fields: []httpjson.Field{stringField("url", true), unsignedField("max", 8), unsignedField("visibility_timeout", 32)}}
var sendSchema = httpjson.Schema{Name: "SendReq", Fields: []httpjson.Field{stringField("url", true), stringField("body", true), unsignedField("delay_seconds", 32), stringField("group_id", false), stringField("dedup_id", false), {Name: "message_attributes", Kind: httpjson.Value, Nullable: true}}}
var deleteMessageSchema = httpjson.Schema{Name: "DeleteMessageReq", Fields: []httpjson.Field{stringField("url", true), stringField("receipt_handle", true), stringField("confirm_name", false)}}
var purgeSchema = httpjson.Schema{Name: "PurgeReq", Fields: []httpjson.Field{stringField("url", true), stringField("confirm_name", true)}}
var redriveSchema = httpjson.Schema{Name: "RedriveReq", Fields: []httpjson.Field{stringField("source_arn", true), stringField("destination_arn", false), stringField("confirm_name", false)}}

func (h *Handler) sqsQueues(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	q, ok := query(w, r, "prefix", "region")
	if !ok {
		return
	}
	row, ok := h.account(w, r, a, p["id"], "sqs_view", nil)
	if !ok {
		return
	}
	v, e := h.o.Service.ListQueues(r.Context(), row, aws.QueuesQuery{Prefix: q.str("prefix"), Region: q.str("region")})
	reply(w, r, v, e)
}
func (h *Handler) sqsAttributes(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	q, ok := query(w, r, "url", "region")
	if !ok {
		return
	}
	url, ok := q.required(w, "url")
	if !ok {
		return
	}
	row, ok := h.account(w, r, a, p["id"], "sqs_view", nil)
	if !ok {
		return
	}
	v, e := h.o.Service.QueueAttributes(r.Context(), row, url, q.str("region"))
	reply(w, r, v, e)
}
func (h *Handler) sqsPeek(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	q, ok := query(w, r, "region")
	if !ok {
		return
	}
	req, ok := decode[aws.PeekRequest](w, r, peekSchema, false)
	if !ok {
		return
	}
	row, ok := h.account(w, r, a, p["id"], aws.SQSPeekOperation, nil)
	if !ok {
		return
	}
	v, e := h.o.Service.PeekQueue(r.Context(), row, req, q.str("region"))
	reply(w, r, v, e)
}
func (h *Handler) sqsSend(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	q, ok := query(w, r, "region")
	if !ok {
		return
	}
	req, ok := decode[aws.SendRequest](w, r, sendSchema, false)
	if !ok {
		return
	}
	row, ok := h.account(w, r, a, p["id"], "sqs_send", nil)
	if !ok {
		return
	}
	v, e := h.o.Service.SendQueue(r.Context(), row, req, q.str("region"))
	var messageID any
	if e == nil {
		messageID = v.MessageID
	}
	h.auditSQSOutcome(r, a, "aws.sqs.send", sqsAuditQueueURL(req.URL), map[string]any{
		"account_id": row.ID, "message_id": messageID, "bytes": len(req.Body),
	}, e)
	reply(w, r, v, e)
}
func (h *Handler) sqsDelete(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	q, ok := query(w, r, "region")
	if !ok {
		return
	}
	req, ok := decode[aws.DeleteMessageRequest](w, r, deleteMessageSchema, false)
	if !ok {
		return
	}
	row, ok := h.account(w, r, a, p["id"], "sqs_delete", nil)
	if !ok {
		return
	}
	e := h.o.Service.DeleteQueueMessage(r.Context(), row, req, q.str("region"))
	h.auditSQSOutcome(r, a, "aws.sqs.delete_message", sqsAuditQueueURL(req.URL), map[string]any{"account_id": row.ID}, e)
	if e != nil {
		problem(w, r, e)
		return
	}
	w.WriteHeader(204)
}
func (h *Handler) sqsPurge(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	q, ok := query(w, r, "region")
	if !ok {
		return
	}
	req, ok := decode[aws.PurgeRequest](w, r, purgeSchema, false)
	if !ok {
		return
	}
	row, ok := h.account(w, r, a, p["id"], "sqs_purge", nil)
	if !ok {
		return
	}
	e := h.o.Service.PurgeQueue(r.Context(), row, req, q.str("region"))
	h.auditSQSOutcome(r, a, "aws.sqs.purge", sqsAuditQueueURL(req.URL), map[string]any{"account_id": row.ID}, e)
	if e != nil {
		problem(w, r, e)
		return
	}
	w.WriteHeader(204)
}
func (h *Handler) sqsRedrive(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	q, ok := query(w, r, "region")
	if !ok {
		return
	}
	req, ok := decode[aws.RedriveRequest](w, r, redriveSchema, false)
	if !ok {
		return
	}
	row, ok := h.account(w, r, a, p["id"], "sqs_redrive", nil)
	if !ok {
		return
	}
	v, e := h.o.Service.RedriveQueue(r.Context(), row, req, q.str("region"))
	var destination, taskHandle any
	if req.DestinationARN != nil {
		destination = sqsAuditQueueARN(*req.DestinationARN)
	}
	if e == nil {
		taskHandle = v.TaskHandle
	}
	h.auditSQSOutcome(r, a, "aws.sqs.redrive", sqsAuditQueueARN(req.SourceARN), map[string]any{
		"account_id": row.ID, "destination_arn": destination, "task_handle": taskHandle,
	}, e)
	reply(w, r, v, e)
}

package awshttp

import (
	"net/http/httptest"
	"testing"

	"otto/internal/awsconsole"
)

func TestSourceAWSRouteSurfaceHas55Bindings50Templates(t *testing.T) {
	f := setup(t)
	endpoints := awsconsole.Endpoints()
	if len(endpoints) != 55 || len(f.h.operations) != 55 {
		t.Fatal("source55 bindings", len(endpoints), len(f.h.operations))
	}
	templates := map[string]bool{}
	bindings := map[string]bool{}
	for _, r := range endpoints {
		if f.h.operations[r.Operation] == nil {
			t.Fatal("missing actual leaf", r.Operation)
		}
		key := r.Method + " " + r.Pattern
		if bindings[key] {
			t.Fatal("duplicate", key)
		}
		bindings[key] = true
		templates[r.Pattern] = true
	}
	if len(templates) != 50 {
		t.Fatal("source50 templates", len(templates))
	}
	for _, key := range []string{"GET /api/v1/aws/status", "POST /api/v1/aws/install", "PATCH /api/v1/aws/accounts/{id}", "PUT /api/v1/aws/accounts/{id}/s3/buckets/{bucket}/object", "POST /api/v1/aws/accounts/{id}/s3/download-jobs/{job}/cancel", "POST /api/v1/aws/accounts/{id}/sqs/queues/peek", "POST /api/v1/aws/accounts/{id}/ec2/instances/{instance_id}/reboot", "GET /api/v1/aws/accounts/{id}/athena/workgroups/{name}", "POST /api/v1/aws/accounts/{id}/athena/query/{qid}/cancel", "POST /api/v1/aws/accounts/{id}/eks/clusters/{name}/import-kubeconfig", "GET /api/v1/aws/accounts/{id}/rds/instances/{identifier}", "GET /api/v1/aws/accounts/{id}/metrics", "POST /api/v1/aws/accounts/{id}/logs/insights/{qid}/stop"} {
		if !bindings[key] {
			t.Fatal("missing", key)
		}
	}
	r := httptest.NewRequest("OPTIONS", "/api/v1/aws/accounts", nil)
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	if w.Code != 405 {
		t.Fatal(w.Code)
	}
}

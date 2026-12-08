package awsconsole

// Endpoint identifies an ordinary AWS Console HTTP route independent of its implementation.
type Endpoint struct {
	Method    string
	Pattern   string
	Operation string
}

var endpoints = [...]Endpoint{
	{"GET", "/api/v1/aws/accounts/{id}/s3/buckets", "s3Buckets"},
	{"GET", "/api/v1/aws/accounts/{id}/s3/buckets/{bucket}/objects", "s3Objects"},
	{"GET", "/api/v1/aws/accounts/{id}/s3/buckets/{bucket}/object", "s3Head"},
	{"PUT", "/api/v1/aws/accounts/{id}/s3/buckets/{bucket}/object", "s3Upload"},
	{"DELETE", "/api/v1/aws/accounts/{id}/s3/buckets/{bucket}/object", "s3Delete"},
	{"POST", "/api/v1/aws/accounts/{id}/s3/buckets/{bucket}/presign", "s3Presign"},
	{"GET", "/api/v1/aws/accounts/{id}/s3/buckets/{bucket}/preview", "s3Preview"},
	{"POST", "/api/v1/aws/accounts/{id}/s3/buckets/{bucket}/download-to", "s3DownloadTo"},
	{"GET", "/api/v1/aws/accounts/{id}/s3/download-jobs/{job}", "s3DownloadJob"},
	{"POST", "/api/v1/aws/accounts/{id}/s3/download-jobs/{job}/cancel", "s3Cancel"},
	{"GET", "/api/v1/aws/accounts/{id}/sqs/queues", "sqsQueues"},
	{"GET", "/api/v1/aws/accounts/{id}/sqs/queues/attributes", "sqsAttributes"},
	{"POST", "/api/v1/aws/accounts/{id}/sqs/queues/peek", "sqsPeek"},
	{"POST", "/api/v1/aws/accounts/{id}/sqs/queues/send", "sqsSend"},
	{"POST", "/api/v1/aws/accounts/{id}/sqs/queues/delete-message", "sqsDelete"},
	{"POST", "/api/v1/aws/accounts/{id}/sqs/queues/purge", "sqsPurge"},
	{"POST", "/api/v1/aws/accounts/{id}/sqs/queues/redrive", "sqsRedrive"},
	{"GET", "/api/v1/aws/accounts/{id}/ec2/instances", "ec2List"},
	{"GET", "/api/v1/aws/accounts/{id}/ec2/instances/{instance_id}", "ec2Detail"},
	{"POST", "/api/v1/aws/accounts/{id}/ec2/instances/{instance_id}/start", "ec2Start"},
	{"POST", "/api/v1/aws/accounts/{id}/ec2/instances/{instance_id}/stop", "ec2Stop"},
	{"POST", "/api/v1/aws/accounts/{id}/ec2/instances/{instance_id}/reboot", "ec2Reboot"},
	{"GET", "/api/v1/aws/accounts/{id}/rds/instances", "rdsList"},
	{"GET", "/api/v1/aws/accounts/{id}/rds/instances/{identifier}", "rdsDetail"},
	{"GET", "/api/v1/aws/accounts/{id}/eks/clusters", "eksList"},
	{"GET", "/api/v1/aws/accounts/{id}/eks/clusters/{name}", "eksDetail"},
	{"POST", "/api/v1/aws/accounts/{id}/eks/clusters/{name}/import-kubeconfig", "eksImport"},
	{"GET", "/api/v1/aws/accounts/{id}/athena/workgroups", "athenaWorkgroups"},
	{"GET", "/api/v1/aws/accounts/{id}/athena/workgroups/{name}", "athenaWorkgroupDetail"},
	{"GET", "/api/v1/aws/accounts/{id}/athena/databases", "athenaDatabases"},
	{"GET", "/api/v1/aws/accounts/{id}/athena/tables", "athenaTables"},
	{"GET", "/api/v1/aws/accounts/{id}/athena/history", "athenaHistory"},
	{"POST", "/api/v1/aws/accounts/{id}/athena/query", "athenaQuery"},
	{"GET", "/api/v1/aws/accounts/{id}/athena/query/{qid}", "athenaStatus"},
	{"POST", "/api/v1/aws/accounts/{id}/athena/query/{qid}/cancel", "athenaCancel"},
	{"GET", "/api/v1/aws/accounts/{id}/logs/groups", "logGroups"},
	{"GET", "/api/v1/aws/accounts/{id}/logs/streams", "logStreams"},
	{"GET", "/api/v1/aws/accounts/{id}/logs/events", "logEvents"},
	{"POST", "/api/v1/aws/accounts/{id}/logs/insights", "startInsights"},
	{"GET", "/api/v1/aws/accounts/{id}/logs/insights/{qid}", "insightsResults"},
	{"POST", "/api/v1/aws/accounts/{id}/logs/insights/{qid}/stop", "stopInsights"},
	{"GET", "/api/v1/aws/accounts/{id}/metrics", "metrics"},
	{"GET", "/api/v1/aws/status", "status"},
	{"POST", "/api/v1/aws/install", "installCLI"},
	{"GET", "/api/v1/aws/discover", "discover"},
	{"GET", "/api/v1/aws/regions", "regions"},
	{"GET", "/api/v1/aws/accounts", "listAccounts"},
	{"POST", "/api/v1/aws/accounts", "createAccount"},
	{"GET", "/api/v1/aws/accounts/{id}", "getAccount"},
	{"PATCH", "/api/v1/aws/accounts/{id}", "updateAccount"},
	{"DELETE", "/api/v1/aws/accounts/{id}", "deleteAccount"},
	{"POST", "/api/v1/aws/accounts/{id}/test", "testAccount"},
	{"GET", "/api/v1/aws/accounts/{id}/permissions", "permissions"},
	{"POST", "/api/v1/aws/accounts/{id}/login", "login"},
	{"GET", "/api/v1/aws/accounts/{id}/s3/buckets/{bucket}/download", "s3Download"},
}

// Endpoints returns the shared binding order without exposing mutable router state.
func Endpoints() []Endpoint { return append([]Endpoint(nil), endpoints[:]...) }

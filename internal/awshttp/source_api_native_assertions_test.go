package awshttp

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"otto/internal/aws"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

type originalAWSSeen struct{ Target, Auth, Token, Body string }

func originalHTTPJSONText(t *testing.T, text string) map[string]any {
	t.Helper()
	var v map[string]any
	d := json.NewDecoder(strings.NewReader(text))
	d.UseNumber()
	if e := d.Decode(&v); e != nil {
		t.Fatal(e)
	}
	return v
}

// Original source: crates/otto-aws/tests/api.rs::logs_tail_and_ec2_list_are_native_with_static_creds; source case SHA256 b4aea916d5a979f44792b0c129433b4d00f62f2a1025a9f01213f88c2f382e2f.
func TestOriginalAWSCase114(t *testing.T) {
	var mu sync.Mutex
	seen := []originalAWSSeen{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, e := io.ReadAll(r.Body)
		if e != nil {
			t.Error(e)
			return
		}
		target := r.Header.Get("X-Amz-Target")
		body := string(data)
		mu.Lock()
		seen = append(seen, originalAWSSeen{target, r.Header.Get("Authorization"), r.Header.Get("X-Amz-Security-Token"), body})
		mu.Unlock()
		var response string
		switch {
		case target == "Logs_20140328.FilterLogEvents" && !strings.Contains(body, "nextToken"):
			response = "{\"events\":[{\"logStreamName\":\"s1\",\"timestamp\":1000,\"message\":\"one\",\"eventId\":\"e1\"}],\"nextToken\":\"p2\"}"
		case target == "Logs_20140328.FilterLogEvents":
			response = "{\"events\":[{\"logStreamName\":\"s1\",\"timestamp\":2000,\"message\":\"two\",\"eventId\":\"e2\"}],\"nextToken\":\"p3\"}"
		case target == "Logs_20140328.GetQueryResults":
			response = "{\"status\":\"Complete\",\"results\":[[{\"field\":\"@message\",\"value\":\"hit\"}]],\"statistics\":{\"recordsMatched\":1.0}}"
		case target == "AmazonAthena.GetQueryExecution":
			response = "{\"QueryExecution\":{\"Status\":{\"State\":\"SUCCEEDED\",\"SubmissionDateTime\":1.7e9},\"Statistics\":{\"DataScannedInBytes\":42,\"TotalExecutionTimeInMillis\":7}}}"
		case target == "AmazonAthena.GetQueryResults":
			response = "{\"ResultSet\":{\"ResultSetMetadata\":{\"ColumnInfo\":[{\"Name\":\"n\",\"Type\":\"integer\"}]},\"Rows\":[{\"Data\":[{\"VarCharValue\":\"n\"}]},{\"Data\":[{\"VarCharValue\":\"1\"}]}]},\"NextToken\":\"a2\"}"
		default:
			response = "<DescribeInstancesResponse><reservationSet><item><instancesSet><item><instanceId>i-0abc1234</instanceId><instanceType>t3.micro</instanceType><instanceState><code>16</code><name>running</name></instanceState><tagSet><item><key>Name</key><value>web</value></item></tagSet></item></instancesSet></item></reservationSet></DescribeInstancesResponse>"
		}
		io.WriteString(w, response)
	}))
	defer server.Close()
	f := setupWithAWS(t, func(o *aws.Options) {
		o.Native = aws.NewNativeClient(aws.NativeOptions{Mode: aws.NativeAWS, Endpoint: server.URL, Client: server.Client()})
	})
	st, a := originalHTTPObject(t, f, "POST", "/aws/accounts", `{"name":"native","auth_mode":"access_keys","region":"eu-central-1","access_key_id":"AKIANATIVEEXAMPLE001","secret_access_key":"nativeSecretExample00000000000000000000","session_token":"nativeTok"}`)

	// source-assert: 1
	if st != 201 {
		t.Fatal("native account create")
	}
	id := a["id"].(string)
	nativeBefore := f.svc.CLIStats().NativeTotal
	st, ev := originalHTTPObject(t, f, "GET", "/aws/accounts/"+id+"/logs/events?group=app&max=2&start=500", "")

	// source-assert: 2
	if st != 200 {
		t.Fatal("native logs status")
	}
	msgs := []string{}
	for _, event := range ev["events"].([]any) {
		msgs = append(msgs, event.(map[string]any)["message"].(string))
	}

	// source-assert: 3
	if !reflect.DeepEqual(msgs, []string{"one", "two"}) {
		t.Fatal("two native pages")
	}

	// source-assert: 4
	if ev["next_token"] != "n1:p3" {
		t.Fatal("native token origin")
	}
	st, inst := originalHTTPObject(t, f, "GET", "/aws/accounts/"+id+"/ec2/instances?state=running", "")

	// source-assert: 5
	if st != 200 {
		t.Fatal("native EC2 list status")
	}

	// source-assert: 6
	if inst["instances"].([]any)[0].(map[string]any)["instance_id"] != "i-0abc1234" {
		t.Fatal("native EC2 id")
	}

	// source-assert: 7
	if inst["instances"].([]any)[0].(map[string]any)["name"] != "web" {
		t.Fatal("native EC2 tag name")
	}
	mu.Lock()
	first := append([]originalAWSSeen(nil), seen...)
	mu.Unlock()

	// source-assert: 8
	if len(first) != 3 {
		t.Fatal("native request count")
	}

	// source-assert: 9
	if first[0].Target != "Logs_20140328.FilterLogEvents" {
		t.Fatal("native Logs target")
	}

	// source-assert: 10
	if !strings.HasPrefix(first[0].Auth, "AWS4-HMAC-SHA256 Credential=AKIANATIVEEXAMPLE001/") || !strings.Contains(first[0].Auth, "/eu-central-1/logs/aws4_request") {
		t.Fatal("native Logs credential scope")
	}

	// source-assert: 11
	if first[0].Token != "nativeTok" {
		t.Fatal("native session token")
	}
	input := originalHTTPJSONText(t, first[0].Body)

	// source-assert: 12
	if input["logGroupName"] != "app" {
		t.Fatal("native first page input")
	}

	// source-assert: 13
	if input["startTime"] != json.Number("500") {
		t.Fatal("native first page input")
	}

	// source-assert: 14
	if input["limit"] != json.Number("2") {
		t.Fatal("native first page input")
	}
	input2 := originalHTTPJSONText(t, first[1].Body)

	// source-assert: 15
	if input2["nextToken"] != "p2" || input2["limit"] != json.Number("1") {
		t.Fatal("remaining-limit page input")
	}

	// source-assert: 16
	if !strings.Contains(first[2].Auth, "/eu-central-1/ec2/aws4_request") {
		t.Fatal("EC2 credential scope")
	}

	// source-assert: 17
	if !strings.Contains(first[2].Body, "Action=DescribeInstances") || !strings.Contains(first[2].Body, "Filter.1.Value.1=running") {
		t.Fatal("native EC2 query filter")
	}
	cliNative := false
	for _, l := range strings.Split(originalHTTPCalls(t, f), "\n") {
		if strings.Contains(l, "AKID=AKIANATIVEEXAMPLE001") && (strings.Contains(l, "filter-log-events") || strings.Contains(l, "describe-instances")) {
			cliNative = true
		}
	}

	// source-assert: 18
	if cliNative {
		t.Fatal("no CLI for native calls")
	}

	// source-assert: 19
	if f.svc.CLIStats().NativeTotal < nativeBefore+3 {
		t.Fatal("native statistics")
	}
	st, ins := originalHTTPObject(t, f, "GET", "/aws/accounts/"+id+"/logs/insights/q-1", "")

	// source-assert: 20
	if st != 200 {
		t.Fatal("native Insights status")
	}

	// source-assert: 21
	if ins["status"] != "Complete" {
		t.Fatal("native Insights result")
	}
	st, ath := originalHTTPObject(t, f, "GET", "/aws/accounts/"+id+"/athena/query/qe-1", "")

	// source-assert: 22
	if st != 200 {
		t.Fatal("native Athena status")
	}

	// source-assert: 23
	if ath["state"] != "SUCCEEDED" {
		t.Fatal("native Athena result")
	}

	// source-assert: 24
	if ath["next_token"] != "n1:a2" {
		t.Fatal("Athena native token")
	}

	// source-assert: 25
	if len(ath["result"].(map[string]any)["rows"].([]any)) != 1 {
		t.Fatal("Athena first result page")
	}
	cliQuery := false
	for _, l := range strings.Split(originalHTTPCalls(t, f), "\n") {
		if strings.Contains(l, "AKID=AKIANATIVEEXAMPLE001") && strings.Contains(l, "get-query") {
			cliQuery = true
		}
	}

	// source-assert: 26
	if cliQuery {
		t.Fatal("no CLI for native status polls")
	}
	st, _ = originalHTTPValue(t, f, "GET", "/aws/accounts/"+id+"/logs/events?group=app&token=eyJjbGki", "")

	// source-assert: 27
	if st == 200 {
		t.Fatal("CLI token cannot resume native")
	}

	// source-assert: 28
	if !strings.Contains(originalHTTPCalls(t, f), "ARGS=logs filter-log-events --log-group-name app") {
		t.Fatal("CLI token follows CLI")
	}

}

// Original source: crates/otto-aws/tests/api.rs::native_transport_failure_falls_back_to_the_cli; source case SHA256 757a4d19680ac98fc71b3cdf59f76bec65ffc3b49603ffd6470314648d0558dd.
func TestOriginalAWSCase115(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "text/html")
		io.WriteString(w, "<html><body>Proxy login required")
	}))
	defer server.Close()
	f := setupWithAWS(t, func(o *aws.Options) {
		o.Native = aws.NewNativeClient(aws.NativeOptions{Mode: aws.NativeAWS, Endpoint: server.URL, Client: server.Client()})
	})
	st, a := originalHTTPObject(t, f, "POST", "/aws/accounts", `{"name":"proxied","auth_mode":"access_keys","region":"ap-south-1","access_key_id":"AKIAPROXIEDEXAMPLE01","secret_access_key":"proxiedSecretExample000000000000000000000"}`)

	// source-assert: 1
	if st != 201 {
		t.Fatal("proxied account created")
	}
	id := a["id"].(string)
	for i := 0; i < 2; i++ {
		st, _ = originalHTTPValue(t, f, "GET", "/aws/accounts/"+id+"/ec2/instances", "")

		// source-assert: 2
		if st != 403 {
			t.Fatal("native transport failure returns actual CLI forbidden")
		}
	}
	cliCalls := 0
	for _, l := range strings.Split(originalHTTPCalls(t, f), "\n") {
		if strings.Contains(l, "AKID=AKIAPROXIEDEXAMPLE01") && strings.Contains(l, "ec2 describe-instances") {
			cliCalls++
		}
	}

	// source-assert: 3
	if cliCalls != 2 {
		t.Fatal("both calls answered by CLI")
	}

	// source-assert: 4
	if hits.Load() != 1 {
		t.Fatal("transport failure backoff")
	}

}

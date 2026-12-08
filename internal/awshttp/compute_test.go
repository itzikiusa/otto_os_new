package awshttp

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAWSHTTPSourceAllRegionBindingsAndWholeAnswerCache(t *testing.T) {
	f := setup(t)
	w := f.call("POST", "/aws/accounts", `{"name":"regions","auth_mode":"profile","profile":"regions-http","region":"eu-west-1"}`)
	if w.Code != 201 {
		t.Fatal(w.Code, w.Body.String())
	}
	var account map[string]any
	if e := json.Unmarshal(w.Body.Bytes(), &account); e != nil {
		t.Fatal(e)
	}
	id := account["id"].(string)
	for _, path := range []string{"ec2/instances", "eks/clusters", "rds/instances"} {
		w = f.call("GET", "/aws/accounts/"+id+"/"+path+"?region=all", "")
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"region_errors":[]`) || !strings.Contains(w.Body.String(), `"region":"eu-west-1"`) {
			t.Fatal(path, w.Code, w.Body.String())
		}
		before, _ := os.ReadFile(filepath.Join(f.dir, "calls.log"))
		w = f.call("GET", "/aws/accounts/"+id+"/"+path+"?region=all", "")
		after, _ := os.ReadFile(filepath.Join(f.dir, "calls.log"))
		if w.Code != 200 || !bytes.Equal(before, after) {
			t.Fatal("whole answer cache missed", path, w.Code, w.Body.String())
		}
	}
}
func TestAWSHTTPSourceEC2ConfirmationAndEKSImport(t *testing.T) {
	f := setup(t)
	id := f.create(t)
	bin := filepath.Join(f.dir, "aws")
	raw, e := os.ReadFile(bin)
	if e != nil {
		t.Fatal(e)
	}
	raw = bytes.Replace(raw, []byte("  *)"), []byte(`  "ec2 start-instances") echo '{"StartingInstances":[{"PreviousState":{"Name":"stopped"},"CurrentState":{"Name":"pending"}}]}';exit 0;;
  "ec2 stop-instances") echo '{"StoppingInstances":[{"PreviousState":{"Name":"running"},"CurrentState":{"Name":"stopping"}}]}';exit 0;;
  *)`), 1)
	if e = os.WriteFile(bin, raw, 0700); e != nil {
		t.Fatal(e)
	}
	base := "/aws/accounts/" + id
	w := f.call("POST", base+"/ec2/instances/i-0abc1234/stop", `{}`)
	if w.Code != 400 || !strings.Contains(w.Body.String(), "confirm_id must equal") {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.call("POST", base+"/ec2/instances/i-0abc1234/start", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "pending") {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.call("POST", base+"/ec2/instances/i-0abc1234/stop", `{"confirm_id":"i-0abc1234"}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.call("POST", base+"/eks/clusters/prod-eu/import-kubeconfig", `{}`)
	if w.Code != 201 || !strings.Contains(w.Body.String(), `"source":"eks"`) {
		t.Fatal(w.Code, w.Body.String())
	}
}

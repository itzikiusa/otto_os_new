package aws

import (
	"context"
	"os"
	"otto/internal/aws/metrics"
	"path/filepath"
	"strings"
	"testing"
)

func TestSourceMetricsRealSingleCommandScratchAndCache(t *testing.T) {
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
prev="";for a in "$@";do if [ "$prev" = --metric-data-queries ];then cp "${a#file://}" "$(dirname "$0")/queries.json";fi;prev="$a";done
printf '{"MetricDataResults":[{"Id":"messages_sent","Timestamps":["2024-06-01T10:00:00Z"],"Values":[3]}]}'
`
	if e := os.WriteFile(bin, []byte(script), 0700); e != nil {
		t.Fatal(e)
	}
	before := s.CLIStats().SpawnedTotal
	q := metrics.Query{Namespace: "AWS/SQS", DimValue: "orders"}
	v, e := s.GetMetrics(ctx, row, q)
	if e != nil || v.Namespace != "AWS/SQS" || len(v.Series) == 0 {
		t.Fatal(v, e)
	}
	v.Series[0].Label = "caller mutation"
	again, e := s.GetMetrics(ctx, row, q)
	if e != nil || again.Series[0].Label == "caller mutation" || s.CLIStats().SpawnedTotal != before+1 {
		t.Fatal(again, e)
	}
	document, e := os.ReadFile(filepath.Join(filepath.Dir(bin), "queries.json"))
	if e != nil || !strings.Contains(string(document), `"Name":"QueueName"`) || !strings.Contains(string(document), `"Value":"orders"`) {
		t.Fatal(string(document), e)
	}
	files, e := os.ReadDir(filepath.Join(s.dataDir, "tmp"))
	if e != nil || len(files) != 0 {
		t.Fatal("metric scratch retained", files, e)
	}
}

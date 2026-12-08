package dbhttp

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/dbdrivers/model"
	"otto/internal/dbviewer"
	"otto/internal/secrets"
	"path/filepath"
	"strings"
	"testing"
)

type uploadTestDriver struct {
	*policyOnlyDriver
	statements []string
	nodes      []*string
}

func (d *uploadTestDriver) RunTracked(_ context.Context, _ model.Config, req model.QueryRequest, _ *model.CancelToken) (model.QueryResult, error) {
	d.statements = append(d.statements, req.Statement)
	d.nodes = append(d.nodes, req.Node)
	rows := uint64(1)
	return model.QueryResult{RowsAffected: &rows}, nil
}

func (d *uploadTestDriver) Detach(string) model.Driver { return d }
func (d *uploadTestDriver) Close(context.Context, string) {
}

func importUploadFixture(t *testing.T) (*handler, *uploadTestDriver, string) {
	t.Helper()
	base, _, _ := handlerFixture(t)
	h := base.(*handler)
	store := h.o.Store
	var id string
	ok(t, store.Reader.QueryRow(`SELECT id FROM connections LIMIT 1`).Scan(&id))
	_, e := store.Writer.Exec(`UPDATE connections SET kind='postgres' WHERE id=?`, id)
	ok(t, e)
	driver := &uploadTestDriver{policyOnlyDriver: &policyOnlyDriver{engine: model.Postgres}}
	drivers := []model.Driver{driver}
	for _, engine := range []model.Engine{model.Mysql, model.Redis, model.Mongodb, model.Clickhouse} {
		drivers = append(drivers, &policyOnlyDriver{engine: engine})
	}
	service := must(dbviewer.New(store, dbviewer.Options{
		Registry: must(dbviewer.NewRegistry(drivers...)),
		Parser:   policyOnlyParser{},
		Secrets:  secrets.NewFileStore(t.TempDir()),
	}))
	h.o.DB = service
	h.policy = newPolicy(store, service)
	t.Cleanup(func() { _ = service.CloseConnection(context.Background(), id) })
	return h, driver, id
}

func sendImportUpload(h http.Handler, who string, agent bool, path string, contentType string, body io.Reader) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", "/api/v1"+path, body)
	req = req.WithContext(auth.WithRequestCredential(req.Context(), auth.RequestCredential{Agent: agent}))
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	req.Header.Set("X-Fixture-User", who)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func assertNoImportTempFiles(t *testing.T, dir string) {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(dir, "otto-import-*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 0 {
		t.Fatalf("leaked temp import files: %v", matches)
	}
}

func TestImportUploadRawBodyMultipartSizeBoundAndTempCleanup(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("TMPDIR", tmpDir)
	h, driver, id := importUploadFixture(t)

	// 1. Raw body upload matching ImportDialog postFile contract (non-root editor allowed).
	csvBody := "name,score\nAlice,1\nBob,2\nCarol,3\n"
	rec := sendImportUpload(h, "alice", false, "/connections/"+id+"/db/import-upload?format=csv&table=people&batch_size=2&confirm_write=false&node=db:analytics", "text/csv", strings.NewReader(csvBody))
	if rec.Code != 200 {
		t.Fatalf("raw upload status=%d body=%s", rec.Code, rec.Body.String())
	}
	var out struct {
		Done    bool   `json:"done"`
		Rows    uint64 `json:"rows"`
		Batches uint64 `json:"batches"`
	}
	ok(t, json.Unmarshal(rec.Body.Bytes(), &out))
	if !out.Done || out.Rows != 2 || out.Batches != 2 {
		t.Fatalf("unexpected raw upload response: %+v", out)
	}
	if len(driver.statements) != 2 || !strings.Contains(driver.statements[0], `INSERT INTO "people" ("name", "score") VALUES`) {
		t.Fatalf("unexpected SQL statements: %v", driver.statements)
	}
	if driver.nodes[0] == nil || *driver.nodes[0] != "analytics" {
		t.Fatalf("expected canonical node 'analytics', got %v", driver.nodes[0])
	}
	assertNoImportTempFiles(t, tmpDir)

	// 2. Multipart upload with form fields + file part.
	var mp bytes.Buffer
	mw := multipart.NewWriter(&mp)
	ok(t, mw.WriteField("format", "json"))
	ok(t, mw.WriteField("table", "events"))
	ok(t, mw.WriteField("batch_size", "10"))
	part, err := mw.CreateFormFile("file", "events.json")
	ok(t, err)
	_, err = part.Write([]byte(`[{"id":1,"kind":"click"}]`))
	ok(t, err)
	ok(t, mw.Close())

	rec = sendImportUpload(h, "alice", false, "/connections/"+id+"/db/import-upload", mw.FormDataContentType(), &mp)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"done":true`) {
		t.Fatalf("multipart upload status=%d body=%s", rec.Code, rec.Body.String())
	}
	if len(driver.statements) != 3 || !strings.Contains(driver.statements[2], `INSERT INTO "events"`) {
		t.Fatalf("unexpected multipart SQL: %v", driver.statements)
	}
	assertNoImportTempFiles(t, tmpDir)

	// 3. Validation failures return 400 and leave zero temp files.
	for _, query := range []string{
		"?format=csv",
		"?table=people",
		"?format=parquet&table=people",
		"?format=csv&table=people&batch_size=nope",
		"?format=csv&table=people&confirm_write=maybe",
	} {
		rec = sendImportUpload(h, "alice", false, "/connections/"+id+"/db/import-upload"+query, "text/csv", strings.NewReader("id\n1\n"))
		if rec.Code != 400 {
			t.Fatalf("query %s: status=%d body=%s", query, rec.Code, rec.Body.String())
		}
		assertNoImportTempFiles(t, tmpDir)
	}

	// 4. Bounded upload size returns 413 for both raw and multipart and cleans up temp files.
	prevMax := importUploadMaxBytes
	importUploadMaxBytes = 32
	t.Cleanup(func() { importUploadMaxBytes = prevMax })

	oversized := strings.Repeat("a", 64)
	rec = sendImportUpload(h, "alice", false, "/connections/"+id+"/db/import-upload?format=csv&table=people", "text/csv", strings.NewReader(oversized))
	if rec.Code != 413 {
		t.Fatalf("raw oversize status=%d body=%s", rec.Code, rec.Body.String())
	}
	assertNoImportTempFiles(t, tmpDir)

	var bigMP bytes.Buffer
	bigMW := multipart.NewWriter(&bigMP)
	ok(t, bigMW.WriteField("format", "csv"))
	ok(t, bigMW.WriteField("table", "people"))
	bigPart, err := bigMW.CreateFormFile("file", "big.csv")
	ok(t, err)
	_, err = bigPart.Write([]byte(oversized))
	ok(t, err)
	ok(t, bigMW.Close())

	rec = sendImportUpload(h, "alice", false, "/connections/"+id+"/db/import-upload", bigMW.FormDataContentType(), &bigMP)
	if rec.Code != 413 {
		t.Fatalf("multipart oversize status=%d body=%s", rec.Code, rec.Body.String())
	}
	assertNoImportTempFiles(t, tmpDir)
}

func TestImportUploadEnforcesRBACReadOnlyAndProdGuards(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("TMPDIR", tmpDir)
	h, driver, id := importUploadFixture(t)
	store := h.o.Store
	csvBody := "name\nAlice\n"

	// 1. Legacy workspace viewer is rejected with 403 before touching disk.
	rec := sendImportUpload(h, "bob", false, "/connections/"+id+"/db/import-upload?format=csv&table=people", "text/csv", strings.NewReader(csvBody))
	if rec.Code != 403 {
		t.Fatalf("viewer upload status=%d body=%s", rec.Code, rec.Body.String())
	}
	assertNoImportTempFiles(t, tmpDir)

	// 2. Read-only connection blocks unconfirmed write with 409 + write_blocked: prefix.
	_, e := store.Writer.Exec(`UPDATE connections SET read_only=1 WHERE id=?`, id)
	ok(t, e)
	rec = sendImportUpload(h, "alice", false, "/connections/"+id+"/db/import-upload?format=csv&table=people&confirm_write=false", "text/csv", strings.NewReader(csvBody))
	if rec.Code != 409 {
		t.Fatalf("read-only unconfirmed status=%d body=%s", rec.Code, rec.Body.String())
	}
	var prob core.Problem
	ok(t, json.Unmarshal(rec.Body.Bytes(), &prob))
	if !strings.HasPrefix(prob.Message, dbviewer.WriteBlockedPrefix) {
		t.Fatalf("expected write_blocked prefix for ImportDialog confirmation, got %q", prob.Message)
	}
	if len(driver.statements) != 0 {
		t.Fatalf("read-only guard did not prevent execution: %v", driver.statements)
	}
	assertNoImportTempFiles(t, tmpDir)

	// Agent session cannot confirm a write on a read-only connection.
	rec = sendImportUpload(h, "alice", true, "/connections/"+id+"/db/import-upload?format=csv&table=people&confirm_write=true", "text/csv", strings.NewReader(csvBody))
	if rec.Code != 403 {
		t.Fatalf("agent confirm status=%d body=%s", rec.Code, rec.Body.String())
	}
	if len(driver.statements) != 0 {
		t.Fatalf("agent confirmation executed write: %v", driver.statements)
	}
	assertNoImportTempFiles(t, tmpDir)

	// Confirmed human upload succeeds on read-only connection.
	rec = sendImportUpload(h, "alice", false, "/connections/"+id+"/db/import-upload?format=csv&table=people&confirm_write=true", "text/csv", strings.NewReader(csvBody))
	if rec.Code != 200 || len(driver.statements) != 1 {
		t.Fatalf("human confirmed read-only upload status=%d body=%s stmts=%d", rec.Code, rec.Body.String(), len(driver.statements))
	}
	assertNoImportTempFiles(t, tmpDir)

	// 3. Prod connection also enforces write_blocked: without confirm_write=true.
	_, e = store.Writer.Exec(`UPDATE connections SET read_only=0, environment='prod' WHERE id=?`, id)
	ok(t, e)
	rec = sendImportUpload(h, "alice", false, "/connections/"+id+"/db/import-upload?format=csv&table=people", "text/csv", strings.NewReader(csvBody))
	if rec.Code != 409 {
		t.Fatalf("prod unconfirmed status=%d body=%s", rec.Code, rec.Body.String())
	}
	prob = core.Problem{}
	ok(t, json.Unmarshal(rec.Body.Bytes(), &prob))
	if !strings.HasPrefix(prob.Message, dbviewer.WriteBlockedPrefix) {
		t.Fatalf("expected prod write_blocked prefix, got %q", prob.Message)
	}
	assertNoImportTempFiles(t, tmpDir)

	// 4. Enforced RBAC policy: discover-only user gets 403 (missing db_data); non-discover user gets 404.
	_, e = store.Writer.Exec(`UPDATE connections SET environment='dev' WHERE id=?`, id)
	ok(t, e)
	repo := access.NewResourceAccessRepo(store)
	_, e = repo.PutPolicy(context.Background(), access.AccessPolicy{
		Kind:       access.Connection,
		ResourceID: id,
		Mode:       access.Enforced,
		Rules: []access.AccessRule{{
			ID:          "bob-discover-only",
			SubjectKind: access.SubjectUser,
			SubjectID:   "bob",
			Effect:      access.Allow,
			Operations:  []string{"discover"},
		}},
	}, 0, access.AccessActor{RealUserID: "root"})
	ok(t, e)

	rec = sendImportUpload(h, "bob", false, "/connections/"+id+"/db/import-upload?format=csv&table=people", "text/csv", strings.NewReader(csvBody))
	if rec.Code != 403 {
		t.Fatalf("enforced discover-only status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = sendImportUpload(h, "alice", false, "/connections/"+id+"/db/import-upload?format=csv&table=people", "text/csv", strings.NewReader(csvBody))
	if rec.Code != 404 {
		t.Fatalf("enforced non-discover status=%d body=%s", rec.Code, rec.Body.String())
	}
	assertNoImportTempFiles(t, tmpDir)
}

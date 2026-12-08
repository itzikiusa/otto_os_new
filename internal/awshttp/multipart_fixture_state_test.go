package awshttp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestAWSHTTPMultipartFixturePublicationAndOwnedAbortState(t *testing.T) {
	f := setup(t)
	id := f.create(t)
	base := "/aws/accounts/" + id + "/s3/buckets/logs-prod/object?overwrite=true&key="
	payload := "exact multipart publication bytes"
	status, response := originalHTTPPut(t, f, base+"up/small.txt", strings.NewReader(payload), int64(len(payload)))
	if status != 201 {
		t.Fatal(status, response)
	}
	published, err := os.ReadFile(filepath.Join(f.dir, "upload.dev"))
	if err != nil || string(published) != payload {
		t.Fatal("multipart completion did not publish the actual uploaded bytes", string(published), err)
	}
	if _, err = os.Stat(filepath.Join(f.dir, "multipart.dev.u-1")); !os.IsNotExist(err) {
		t.Fatal("completed multipart state retained", err)
	}
	status, response = originalHTTPPut(t, f, base+"up/big.bin", &originalHTTPDisconnect{}, 10*1024*1024)
	if status < 400 || status >= 500 {
		t.Fatal(status, response)
	}
	aborted, err := os.ReadFile(filepath.Join(f.dir, "aborted.dev"))
	if err != nil || string(aborted) != "u-1" {
		t.Fatal("the exact owned upload was not aborted", string(aborted), err)
	}
	if _, err = os.Stat(filepath.Join(f.dir, "multipart.dev.u-1")); !os.IsNotExist(err) {
		t.Fatal("aborted multipart state retained", err)
	}
	unchanged, err := os.ReadFile(filepath.Join(f.dir, "upload.dev"))
	if err != nil || string(unchanged) != payload {
		t.Fatal("interruption replaced an already published object", string(unchanged), err)
	}
	leftovers, err := filepath.Glob(filepath.Join(f.dir, "s3-owned-upload-*"))
	if err != nil || len(leftovers) != 0 {
		t.Fatal("HTTP stack returned before owned local upload cleanup", leftovers, err)
	}
}

func TestAWSHTTPMultipartFixtureSplitsBoundedPartsAndRetires(t *testing.T) {
	f := setup(t)
	id := f.create(t)
	payload := strings.Repeat("x", 6*1024*1024)
	status, response := originalHTTPPut(t, f, "/aws/accounts/"+id+"/s3/buckets/logs-prod/object?key=up/bounded.bin&overwrite=true", strings.NewReader(payload), int64(len(payload)))
	if status != 201 || response["size"] != json.Number(strconv.Itoa(len(payload))) {
		t.Fatal(status, response)
	}
	published, err := os.ReadFile(filepath.Join(f.dir, "upload.dev"))
	if err != nil || string(published) != payload {
		t.Fatal("multipart body publication differs from actual HTTP input", len(published), err)
	}
	maximum, err := os.ReadFile(filepath.Join(f.dir, "part-max.dev"))
	if err != nil || string(maximum) != "5242880" {
		t.Fatal("bounded multipart spool did not split at the source five-MiB part floor", string(maximum), err)
	}
	parts, err := os.ReadFile(filepath.Join(f.dir, "part-count.dev"))
	if err != nil || string(parts) != "2" {
		t.Fatal("multipart completion did not join both actual part files", string(parts), err)
	}
	leftovers, err := filepath.Glob(filepath.Join(f.dir, "s3-owned-upload-*"))
	if err != nil || len(leftovers) != 0 {
		t.Fatal("owned part spool remained after publication", leftovers, err)
	}
}

func TestAWSHTTPMultipartFixtureRejectsDeclaredBodyMismatchWithoutPublishing(t *testing.T) {
	for _, mismatch := range []struct {
		name, body string
		declared   int64
	}{{"short", "abc", 5}, {"long", "abcde", 3}} {
		t.Run(mismatch.name, func(t *testing.T) {
			f := setup(t)
			id := f.create(t)
			status, response := originalHTTPPut(t, f, "/aws/accounts/"+id+"/s3/buckets/logs-prod/object?key=up/mismatch.bin&overwrite=true", strings.NewReader(mismatch.body), mismatch.declared)
			if status < 400 || status >= 500 {
				t.Fatal(status, response)
			}
			if _, err := os.Stat(filepath.Join(f.dir, "upload.dev")); !os.IsNotExist(err) {
				t.Fatal("mismatched body published an object", err)
			}
			aborted, err := os.ReadFile(filepath.Join(f.dir, "aborted.dev"))
			if err != nil || string(aborted) != "u-1" {
				t.Fatal("mismatched body did not abort its exact owned upload", string(aborted), err)
			}
			leftovers, err := filepath.Glob(filepath.Join(f.dir, "s3-owned-upload-*"))
			if err != nil || len(leftovers) != 0 {
				t.Fatal("mismatched body left an owned part spool", leftovers, err)
			}
		})
	}
}

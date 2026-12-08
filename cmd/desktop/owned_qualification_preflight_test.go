//go:build otto_owned_qualification

package main

import (
	"os"
	"testing"
)

func TestPreparedQualificationRequiresExactRootAndFreshMarker(t *testing.T) {
	good := "/private/tmp/oqn-fixture"
	body := []byte("otto-owned-qualification-v1\n" + good + "\n")
	if e := validatePreparedQualification(good, body, 0600, 501, 501); e != nil {
		t.Fatal(e)
	}
	for _, root := range []string{"/Users/owner/profile", "/private/tmp/other", "/private/tmp/oqn-", "/private/tmp/oqn-a/../oqn-fixture", "/tmp/oqn-fixture"} {
		if e := validatePreparedQualification(root, body, 0600, 501, 501); e == nil {
			t.Fatal("accepted non-owned prepared root", root)
		}
	}
	for _, tc := range []struct {
		body  []byte
		mode  os.FileMode
		owner uint32
	}{{nil, 0600, 501}, {[]byte("otto-owned-qualification-v1\n/private/tmp/oqn-other\n"), 0600, 501}, {body, 0644, 501}, {body, os.ModeSymlink | 0600, 501}, {body, 0600, 502}} {
		if e := validatePreparedQualification(good, tc.body, tc.mode, tc.owner, 501); e == nil {
			t.Fatal("accepted invalid preparation marker")
		}
	}
}

package scripts

import (
	"fmt"
	"testing"
)

func machRecordBytesForTest(code int) []byte {
	return []byte(fmt.Sprintf(`{"pid":12345,"action":"lookup","setup":true,"lookup":%d,"kernel":0,"ping":false,"pings":0,"stopped":false,"cleanup":true,"errno":0,"unregister_attempted":false,"unregister_code":0,"destroy_attempted":false,"destroy_code":0,"deallocate_attempted":false,"deallocate_code":0}`, code))
}

func TestOwnedMachRecordDoesNotConfuseUnknownServiceWithPermissionDenial(t *testing.T) {
	for _, code := range []int{0, 1100, 1102} {
		raw := machRecordBytesForTest(code)
		record, err := decodeOwnedMach(raw, 12345)
		if err != nil || record.Lookup != code {
			t.Fatal("typed Mach status was lost", record, err)
		}
		if ownedMachDenied(record) != (code == 1100) {
			t.Fatal("wrong Mach denial classification", code)
		}
	}
}
func TestOwnedMachRecordRejectsAmbiguousOrSensitiveMetadata(t *testing.T) {
	for _, raw := range []string{
		`{}`, `{"pid":12345,"pid":12345}`, `{"pid":99999,"action":"lookup","setup":true,"lookup":1100,"kernel":0,"ping":false,"pings":0,"stopped":false,"cleanup":true,"errno":0,"unregister_attempted":false,"unregister_code":0,"destroy_attempted":false,"destroy_code":0,"deallocate_attempted":false,"deallocate_code":0}`,
		`{"pid":12345,"action":"lookup","setup":true,"lookup":1100,"kernel":0,"ping":false,"pings":0,"stopped":false,"cleanup":true,"errno":0,"unregister_attempted":false,"unregister_code":0,"destroy_attempted":false,"destroy_code":0,"deallocate_attempted":false,"deallocate_code":0,"service":"MUST_NOT_LOG"}`,
		`{"pid":12345,"action":"lookup","setup":false,"lookup":1100,"kernel":0,"ping":false,"pings":0,"stopped":false,"cleanup":true,"errno":0,"unregister_attempted":false,"unregister_code":0,"destroy_attempted":false,"destroy_code":0,"deallocate_attempted":false,"deallocate_code":0}`,
		`{"pid":12345,"action":"lookup","setup":true,"lookup":1100,"kernel":0,"ping":null,"pings":0,"stopped":false,"cleanup":true,"errno":0,"unregister_attempted":false,"unregister_code":0,"destroy_attempted":false,"destroy_code":0,"deallocate_attempted":false,"deallocate_code":0}`,
	} {
		if _, err := decodeOwnedMach([]byte(raw), 12345); err == nil {
			t.Fatal("ambiguous/unowned/setup/private record accepted")
		}
	}
}

func TestOwnedMachCleanupPhasesRetainActualStatus(t *testing.T) {
	raw := []byte(`{"pid":12345,"action":"serve","setup":true,"lookup":0,"kernel":0,"ping":false,"pings":2,"stopped":true,"cleanup":false,"errno":0,"unregister_attempted":true,"unregister_code":1100,"destroy_attempted":true,"destroy_code":0,"deallocate_attempted":false,"deallocate_code":0}`)
	record, err := decodeOwnedMach(raw, 12345)
	if err != nil || !record.UnregisterAttempted || record.UnregisterCode != 1100 || !record.DestroyAttempted || record.DestroyCode != 0 || record.Cleanup {
		t.Fatal("raw cleanup failure phases lost", record, err)
	}
}

func TestOwnedMachServerCleanupRequiresBothOwnedRightsAndNoFailedReregistration(t *testing.T) {
	clean := ownedMachRecord{Action: "serve", Lookup: 0, Kernel: 0, Pings: 2, Stopped: true, Cleanup: true, DestroyAttempted: true, DeallocateAttempted: true}
	if !ownedMachServerClean(clean) {
		t.Fatal("both successfully released owned rights rejected")
	}
	for _, mutate := range []func(*ownedMachRecord){
		func(r *ownedMachRecord) { r.UnregisterAttempted = true; r.UnregisterCode = 1101 },
		func(r *ownedMachRecord) { r.DestroyAttempted = false },
		func(r *ownedMachRecord) { r.DestroyCode = 17 },
		func(r *ownedMachRecord) { r.DeallocateAttempted = false },
		func(r *ownedMachRecord) { r.DeallocateCode = 17 },
		func(r *ownedMachRecord) { r.Cleanup = false },
		func(r *ownedMachRecord) { r.Pings = 1 },
		func(r *ownedMachRecord) { r.Stopped = false },
	} {
		bad := clean
		mutate(&bad)
		if ownedMachServerClean(bad) {
			t.Fatal("failed/skipped cleanup or missing positive control accepted")
		}
	}
}

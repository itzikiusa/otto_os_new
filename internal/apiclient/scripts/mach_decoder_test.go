package scripts

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strconv"
)

type ownedMachRecord struct {
	PID                                                        int
	Action                                                     string
	Lookup, Kernel, Pings                                      int
	Ping, Stopped, Cleanup                                     bool
	UnregisterAttempted, DestroyAttempted, DeallocateAttempted bool
	UnregisterCode, DestroyCode, DeallocateCode                int
}

func decodeOwnedMach(raw []byte, pid int) (ownedMachRecord, error) {
	invalid := errors.New("invalid owned Mach fixture metadata")
	if pid <= 0 || len(raw) > 4096 {
		return ownedMachRecord{}, invalid
	}
	allowed := map[string]bool{"pid": true, "action": true, "setup": true, "lookup": true, "kernel": true, "ping": true, "pings": true, "stopped": true, "cleanup": true, "errno": true, "unregister_attempted": true, "unregister_code": true, "destroy_attempted": true, "destroy_code": true, "deallocate_attempted": true, "deallocate_code": true}
	fields := map[string]json.RawMessage{}
	dec := json.NewDecoder(bytes.NewReader(raw))
	token, err := dec.Token()
	if err != nil || token != json.Delim('{') {
		return ownedMachRecord{}, invalid
	}
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return ownedMachRecord{}, invalid
		}
		name, ok := key.(string)
		if !ok || !allowed[name] || fields[name] != nil {
			return ownedMachRecord{}, invalid
		}
		var value json.RawMessage
		if dec.Decode(&value) != nil {
			return ownedMachRecord{}, invalid
		}
		fields[name] = value
	}
	token, err = dec.Token()
	if err != nil || token != json.Delim('}') || len(fields) != len(allowed) {
		return ownedMachRecord{}, invalid
	}
	if _, err = dec.Token(); err != io.EOF {
		return ownedMachRecord{}, invalid
	}
	integer := func(name string) (int, error) {
		v, err := strconv.ParseInt(string(fields[name]), 10, 32)
		if err != nil || v < 0 {
			return 0, invalid
		}
		return int(v), nil
	}
	boolean := func(name string) (bool, error) {
		switch string(fields[name]) {
		case "true":
			return true, nil
		case "false":
			return false, nil
		default:
			return false, invalid
		}
	}
	var action string
	if json.Unmarshal(fields["action"], &action) != nil || !(action == "serve" || action == "lookup" || action == "stop" || action == "missing") {
		return ownedMachRecord{}, invalid
	}
	actualPID, e1 := integer("pid")
	lookup, e2 := integer("lookup")
	kernel, e3 := integer("kernel")
	pings, e4 := integer("pings")
	errno, e5 := integer("errno")
	setup, e6 := boolean("setup")
	ping, e7 := boolean("ping")
	stopped, e8 := boolean("stopped")
	cleanup, e9 := boolean("cleanup")
	unreg, e10 := boolean("unregister_attempted")
	unregCode, e11 := integer("unregister_code")
	destroy, e12 := boolean("destroy_attempted")
	destroyCode, e13 := integer("destroy_code")
	deallocate, e14 := boolean("deallocate_attempted")
	deallocateCode, e15 := integer("deallocate_code")
	if e10 != nil || e11 != nil || e12 != nil || e13 != nil || e14 != nil || e15 != nil || (!unreg && unregCode != 0) || (!destroy && destroyCode != 0) || (!deallocate && deallocateCode != 0) {
		return ownedMachRecord{}, invalid
	}
	if e1 != nil || e2 != nil || e3 != nil || e4 != nil || e5 != nil || e6 != nil || e7 != nil || e8 != nil || e9 != nil || actualPID != pid || !setup || errno != 0 || pings > 16 {
		return ownedMachRecord{}, invalid
	}
	return ownedMachRecord{PID: actualPID, Action: action, Lookup: lookup, Kernel: kernel, Pings: pings, Ping: ping, Stopped: stopped, Cleanup: cleanup, UnregisterAttempted: unreg, UnregisterCode: unregCode, DestroyAttempted: destroy, DestroyCode: destroyCode, DeallocateAttempted: deallocate, DeallocateCode: deallocateCode}, nil
}
func ownedMachDenied(record ownedMachRecord) bool {
	return record.Action == "lookup" && record.Lookup == 1100 && record.Kernel == 0 && !record.Ping && record.Cleanup
}

// Server cleanup must release both owned rights. No failed/attempted null
// re-registration is accepted as clean, even if a fixture claims Cleanup=true.
func ownedMachServerClean(record ownedMachRecord) bool {
	return record.Action == "serve" && record.Lookup == 0 && record.Kernel == 0 && record.Pings == 2 && record.Stopped && record.Cleanup && !record.UnregisterAttempted && record.UnregisterCode == 0 && record.DestroyAttempted && record.DestroyCode == 0 && record.DeallocateAttempted && record.DeallocateCode == 0
}

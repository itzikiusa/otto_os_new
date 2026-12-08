//go:build linux

package processidentity

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

func nativeOwnedGroupSnapshot(group PID) ([]ownedGroupMember, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	rows := []ownedGroupMember{}
	for _, entry := range entries {
		value, err := strconv.ParseUint(entry.Name(), 10, 32)
		if err != nil || value == 0 {
			continue
		}
		raw, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "stat"))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		end := bytes.LastIndexByte(raw, ')')
		begin := bytes.IndexByte(raw, ' ')
		if begin <= 0 || end < begin {
			return nil, syscall.EIO
		}
		actual, err := strconv.ParseUint(string(raw[:begin]), 10, 32)
		if err != nil || actual != value {
			return nil, syscall.EIO
		}
		fields := strings.Fields(string(raw[end+1:]))
		if len(fields) < 3 {
			return nil, syscall.EIO
		}
		actualGroup, err := strconv.ParseUint(fields[2], 10, 32)
		if err != nil {
			return nil, err
		}
		if PID(actualGroup) != group {
			continue
		}
		rows = append(rows, ownedGroupMember{PID: PID(value), Group: PID(actualGroup), Zombie: fields[0] == "Z"})
		if len(rows) > maxOwnedGroupMembers {
			return nil, syscall.EOVERFLOW
		}
	}
	return rows, nil
}

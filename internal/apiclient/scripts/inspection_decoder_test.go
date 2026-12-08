package scripts

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strconv"
)

// Private test-fixture protocol only. Never part of API job/production wire.
// Errors intentionally exclude supplied records, environment and path values.
type ownedInspection struct {
	PID         int
	ImageMatch  bool
	EnvMarker   bool
	SentinelFDs int
	FDCount     int
}

func decodeOwnedInspection(raw []byte, ownedPID int) (ownedInspection, error) {
	invalid := errors.New("invalid owned inspection metadata")
	if ownedPID <= 0 || len(raw) > 4096 {
		return ownedInspection{}, invalid
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	token, err := dec.Token()
	if err != nil || token != json.Delim('{') {
		return ownedInspection{}, invalid
	}
	fields := map[string]json.RawMessage{}
	allowed := map[string]bool{"pid": true, "setup": true, "image_match": true, "env_marker": true, "sentinel_fds": true, "fd_count": true, "errno": true}
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return ownedInspection{}, invalid
		}
		name, ok := key.(string)
		if !ok || !allowed[name] || fields[name] != nil {
			return ownedInspection{}, invalid
		}
		var value json.RawMessage
		if dec.Decode(&value) != nil {
			return ownedInspection{}, invalid
		}
		fields[name] = value
	}
	token, err = dec.Token()
	if err != nil || token != json.Delim('}') || len(fields) != len(allowed) {
		return ownedInspection{}, invalid
	}
	if _, err = dec.Token(); err != io.EOF {
		return ownedInspection{}, invalid
	}
	integer := func(name string) (int64, error) { return strconv.ParseInt(string(fields[name]), 10, 64) }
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
	pid, e1 := integer("pid")
	fd, e2 := integer("fd_count")
	matches, e3 := integer("sentinel_fds")
	errno, e4 := integer("errno")
	setup, e5 := boolean("setup")
	image, e6 := boolean("image_match")
	marker, e7 := boolean("env_marker")
	if e1 != nil || e2 != nil || e3 != nil || e4 != nil || e5 != nil || e6 != nil || e7 != nil || pid != int64(ownedPID) || !setup || errno != 0 || fd < 0 || fd > 4096 || matches < 0 || matches > fd {
		return ownedInspection{}, invalid
	}
	return ownedInspection{PID: ownedPID, ImageMatch: image, EnvMarker: marker, SentinelFDs: int(matches), FDCount: int(fd)}, nil
}

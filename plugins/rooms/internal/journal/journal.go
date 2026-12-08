// Package journal scans owner-authorized, stopped recap journal files.
package journal

type Identity struct {
	Device       uint64 `json:"dev"`
	Inode        uint64 `json:"inode"`
	Bytes        int64  `json:"len"`
	ModifiedSec  int64  `json:"msec"`
	ModifiedNano int64  `json:"mnano"`
	ChangedSec   int64  `json:"csec"`
	ChangedNano  int64  `json:"cnano"`
}

type Input struct {
	Root     string   `json:"root"`
	Archive  string   `json:"archive"`
	Expected Identity `json:"expected"`
}

type Record struct {
	Sequence uint64 `json:"sequence"`
	Offset   uint64 `json:"offset"`
	Length   uint64 `json:"length,omitempty"`
}

type Index struct {
	Rows         uint64   `json:"rows"`
	Extent       uint64   `json:"extent"`
	FileBytes    uint64   `json:"file_bytes"`
	Offsets      []Record `json:"offsets"`
	Other        []Record `json:"other"`
	SuspectBreak bool     `json:"suspect_break,omitempty"`
}

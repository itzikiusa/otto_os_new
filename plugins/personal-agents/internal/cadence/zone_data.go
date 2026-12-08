package cadence

import (
	"archive/zip"
	"bytes"
	_ "embed"
	"io"
	"strings"
	"sync"
	"time"
)

// TZDBVersion matches the bundled chrono-tz 0.10.4 database.
const TZDBVersion = "2025b"

//go:embed zoneinfo-2025b.zip
var zoneData []byte

var zones = sync.OnceValue(func() *zip.Reader {
	archive, err := zip.NewReader(bytes.NewReader(zoneData), int64(len(zoneData)))
	if err != nil {
		panic(err) // Validated at build time by the bundled cadence tests.
	}
	return archive
})

// TaskTZ matches Otto's UTC default without consulting device-local TZ data.
func TaskTZ(name string) *time.Location {
	name = strings.TrimSpace(name)
	if name == "" || name == "UTC" || name == "Local" {
		return time.UTC
	}
	file, err := zones().Open(name)
	if err != nil {
		return time.UTC
	}
	defer file.Close()
	data, err := io.ReadAll(file)
	if err != nil {
		return time.UTC
	}
	location, err := time.LoadLocationFromTZData(name, data)
	if err != nil {
		return time.UTC
	}
	return location
}

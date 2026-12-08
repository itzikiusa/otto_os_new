package mysql

import (
	"bytes"
	"context"
	"net"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/exporter"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"strings"
	"testing"
)

func TestNativeStreamingExportPreservesEmptyHeaderAndBypassesCellCap(t *testing.T) {
	huge := strings.Repeat("z", model.MaxCellChars+1)
	for _, empty := range []bool{false, true} {
		t.Run(map[bool]string{true: "empty", false: "huge"}[empty], func(t *testing.T) {
			f := newMySQLFixture(t, false, false, nil, func(c net.Conn, q string) bool {
				if q == "SELECT CONNECTION_ID(), DATABASE()" {
					_ = mysqlTextRows(c, []string{"CONNECTION_ID()", "DATABASE()"}, [][]*string{{ptr("94"), nil}})
					return true
				}
				if q == "SELECT * FROM t" {
					var rows [][]*string
					if !empty {
						rows = textRows([]string{huge})
					}
					_ = mysqlTextRows(c, []string{"value"}, rows)
					return true
				}
				return false
			})
			cfg := fixtureConfig(f)
			p := newPoolManager()
			defer p.Close(context.Background(), cfg.CacheKey())
			var out bytes.Buffer
			counts, e := newCatalog(p).export(context.Background(), scriptParser(t), cfg, " SELECT * FROM t ", nil, model.CSVWithNames, nil, exporter.NewDirectWriter(&out))
			expected := "value\n"
			if !empty {
				expected += huge + "\n"
			}
			if e != nil || out.String() != expected || counts.Bytes != uint64(len(expected)) {
				t.Fatal("stream export/header/cell cap", counts, e, len(out.String()), len(expected))
			}
			wantRows := uint64(1)
			if empty {
				wantRows = 0
			}
			if counts.Rows != wantRows {
				t.Fatal(counts)
			}
		})
	}
}
func TestStreamingExportRejectsMultipleStatementsBeforeDial(t *testing.T) {
	cfg := model.Config{}
	_, e := newCatalog(newPoolManager()).export(context.Background(), scriptParser(t), cfg, "SELECT 1; SELECT 2", nil, model.CSV, nil, exporter.NewDirectWriter(&bytes.Buffer{}))
	if e == nil || !strings.Contains(e.Error(), "export requires one row-returning statement") {
		t.Fatal(e)
	}
}

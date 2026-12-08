package adoptionqualify

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"github.com/mattn/go-sqlite3"
	"io"
	"net/url"
	"regexp"
	"strings"
)

type readonlyConnector struct {
	dsn    string
	driver *sqlite3.SQLiteDriver
}

func (c readonlyConnector) Connect(ctx context.Context) (driver.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return c.driver.Open(c.dsn)
}
func (c readonlyConnector) Driver() driver.Driver { return c.driver }

var ftsModule = regexp.MustCompile(`(?i)\bUSING\s+fts5\s*\(`)

func initializeFTS(c *sqlite3.SQLiteConn) error {
	for _, name := range []string{"vault_fts", "memories_fts", "design_search_fts"} {
		rows, err := c.Query("SELECT sql FROM sqlite_master WHERE type='table' AND name=?", []driver.Value{name})
		if err != nil {
			return err
		}
		values := make([]driver.Value, 1)
		err = rows.Next(values)
		closeErr := rows.Close()
		if err == io.EOF {
			if closeErr != nil {
				return closeErr
			}
			continue
		}
		if err != nil || closeErr != nil {
			return errQualification
		}
		source, ok := values[0].(string)
		if !ok || !ftsModule.MatchString(source) {
			return errQualification
		}
		// Immutable+query_only already deny physical writes. Finish the source's
		// known FTS declaration before its internal schema-update authorization can
		// conflict with the final deny-write authorizer. No document body is fetched.
		counts, err := c.Query(`SELECT count(*) FROM "`+name+`"`, nil)
		if err != nil {
			return err
		}
		err = counts.Next(values)
		closeErr = counts.Close()
		if err != nil || closeErr != nil {
			return errQualification
		}
	}
	return nil
}
func openReadOnly(path string) (*sql.DB, error) {
	uri := url.URL{Scheme: "file", Path: path}
	params := url.Values{"mode": {"ro"}, "immutable": {"1"}, "_query_only": {"true"}, "_busy_timeout": {"5000"}}
	uri.RawQuery = params.Encode()
	d := &sqlite3.SQLiteDriver{ConnectHook: func(c *sqlite3.SQLiteConn) error {
		if _, err := c.Exec("PRAGMA query_only=ON", nil); err != nil {
			return err
		}
		if err := initializeFTS(c); err != nil {
			return err
		}
		c.RegisterAuthorizer(func(action int, a, b, database string) int {
			switch action {
			case sqlite3.SQLITE_SELECT, sqlite3.SQLITE_READ:
				return sqlite3.SQLITE_OK
			case sqlite3.SQLITE_FUNCTION:
				if strings.EqualFold(b, "load_extension") {
					return sqlite3.SQLITE_DENY
				}
				return sqlite3.SQLITE_OK
			case sqlite3.SQLITE_TRANSACTION:
				if a == "BEGIN" || a == "ROLLBACK" {
					return sqlite3.SQLITE_OK
				}
			case sqlite3.SQLITE_PRAGMA:
				switch a {
				case "quick_check", "foreign_key_check", "table_info":
					return sqlite3.SQLITE_OK
				case "query_only", "data_version":
					if b == "" {
						return sqlite3.SQLITE_OK
					}
				}
			}
			return sqlite3.SQLITE_DENY
		})
		return nil
	}}
	db := sql.OpenDB(readonlyConnector{dsn: uri.String(), driver: d})
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	return db, nil
}

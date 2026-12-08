package mysql

import (
	"encoding/base64"
	"fmt"
	native "github.com/go-sql-driver/mysql"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"strconv"
	"unicode/utf8"
)

// sourceColumnType ports SQLx ColumnType::name(flags,max_size), rather than
// guessing from database/sql's normalized names (which discard relevant bits).
func sourceColumnType(m native.NativeColumnMetadata) (string, error) {
	unsigned, binary, enum := m.Flags&32 != 0, m.Flags&128 != 0, m.Flags&256 != 0
	switch m.Type {
	case 1:
		if m.Length == 1 {
			return "BOOLEAN", nil
		}
		if unsigned {
			return "TINYINT UNSIGNED", nil
		}
		return "TINYINT", nil
	case 2:
		if unsigned {
			return "SMALLINT UNSIGNED", nil
		}
		return "SMALLINT", nil
	case 3:
		if unsigned {
			return "INT UNSIGNED", nil
		}
		return "INT", nil
	case 8:
		if unsigned {
			return "BIGINT UNSIGNED", nil
		}
		return "BIGINT", nil
	case 9:
		if unsigned {
			return "MEDIUMINT UNSIGNED", nil
		}
		return "MEDIUMINT", nil
	case 4:
		return "FLOAT", nil
	case 5:
		return "DOUBLE", nil
	case 6:
		return "NULL", nil
	case 7:
		return "TIMESTAMP", nil
	case 10:
		return "DATE", nil
	case 11:
		return "TIME", nil
	case 12:
		return "DATETIME", nil
	case 13:
		return "YEAR", nil
	case 16:
		return "BIT", nil
	case 245:
		return "JSON", nil
	case 0, 246:
		return "DECIMAL", nil
	case 247:
		return "ENUM", nil
	case 248:
		return "SET", nil
	case 255:
		return "GEOMETRY", nil
	case 254:
		if binary {
			return "BINARY", nil
		}
		if enum {
			return "ENUM", nil
		}
		return "CHAR", nil
	case 15, 253:
		if binary {
			return "VARBINARY", nil
		}
		return "VARCHAR", nil
	case 249:
		if binary {
			return "TINYBLOB", nil
		}
		return "TINYTEXT", nil
	case 250:
		if binary {
			return "MEDIUMBLOB", nil
		}
		return "MEDIUMTEXT", nil
	case 251:
		if binary {
			return "LONGBLOB", nil
		}
		return "LONGTEXT", nil
	case 252:
		if binary {
			return "BLOB", nil
		}
		return "TEXT", nil
	default:
		return "", fmt.Errorf("unknown column type 0x%02x", m.Type)
	}
}

func resultColumn(name, typ string, metadata native.NativeColumnMetadata) model.Column {
	column := model.TypedColumn(name, typ)
	if metadata.Charset != 63 && typ != "GEOMETRY" {
		column.Binary = false
	}
	return column
}

func decodeNativeCell(typ string, raw any, m native.NativeColumnMetadata) any {
	if raw == nil {
		return nil
	}
	if m.Type == 16 {
		if m.Flags&32 != 0 {
			var b []byte
			switch v := raw.(type) {
			case []byte:
				b = v
			case string:
				b = []byte(v)
			}
			var n uint64
			for _, v := range b {
				n = (n << 8) | uint64(v)
			}
			return model.U64ToJSON(n)
		}
		if n, e := strconv.ParseInt(text(raw), 10, 8); e == nil {
			return n != 0
		}
	}
	if m.Flags&32 != 0 {
		switch m.Type {
		case 1, 2, 3, 8, 9, 13:
			if n, e := strconv.ParseUint(text(raw), 10, 64); e == nil {
				return model.U64ToJSON(n)
			}
		}
	}
	if m.Type == 13 && m.Flags&32 == 0 {
		return text(raw)
	}
	// SQLx string compatibility uses the full collation, not its low byte.
	if m.Charset == 63 {
		switch typ {
		case "CHAR", "VARCHAR", "TINYTEXT", "TEXT", "MEDIUMTEXT", "LONGTEXT", "ENUM":
			switch v := raw.(type) {
			case []byte:
				return base64.StdEncoding.EncodeToString(v)
			case string:
				return base64.StdEncoding.EncodeToString([]byte(v))
			}
		}
	}
	if m.Charset != 63 {
		switch typ {
		case "BINARY", "VARBINARY", "TINYBLOB", "BLOB", "MEDIUMBLOB", "LONGBLOB":
			if s := text(raw); utf8.ValidString(s) {
				return s
			}
		}
	}
	return decodeCell(typ, raw)
}

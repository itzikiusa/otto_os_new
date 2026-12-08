package mongodb

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/itzikiusa/otto-plugin-connectors/internal/core"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbconfig"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"net"
	"os"
	"strconv"
	"strings"
	"time"
)

func looksLikeSQL(source string) bool {
	s := strings.TrimLeft(source, " \t\r\n")
	return len(s) >= 6 && strings.EqualFold(s[:6], "select")
}
func looksLikeScript(source string) bool {
	block := false
	strip := func(text string, inBlock *bool) string {
		for {
			text = strings.TrimLeft(text, " \t\r\n")
			if *inBlock {
				i := strings.Index(text, "*/")
				if i < 0 {
					return ""
				}
				text = text[i+2:]
				*inBlock = false
			} else if strings.HasPrefix(text, "/*") {
				text = text[2:]
				*inBlock = true
			} else if strings.HasPrefix(text, "//") {
				return ""
			} else {
				return text
			}
		}
	}
	for _, raw := range strings.Split(source, "\n") {
		line := strip(raw, &block)
		end := 0
		for end < len(line) && identContinue(line[end]) {
			end++
		}
		word := line[:end]
		tailComment := false
		tail := strip(line[end:], &tailComment)
		reserved := false
		switch word {
		case "const", "let", "var", "function", "async", "class", "if", "for", "while", "do", "switch", "try", "throw", "return", "break", "continue", "debugger":
			reserved = true
		}
		if reserved && !strings.HasPrefix(tail, ":") || word == "print" && strings.HasPrefix(tail, "(") || strings.HasPrefix(line, "db.getSiblingDB(") || strings.HasPrefix(line, "process.env") {
			return true
		}
	}
	return false
}
func singleDBExpression(source string) (string, bool) {
	statements := splitStatements(source)
	if len(statements) != 1 {
		return "", false
	}
	statement := statements[0]
	rest, ok := strings.CutPrefix(statement, "db.")
	if !ok {
		return "", false
	}
	for {
		rest = cleanStatement(rest)
		if rest == "" {
			return "", false
		}
		end := 0
		for end < len(rest) && identContinue(rest[end]) {
			end++
		}
		if end == 0 {
			return "", false
		}
		tail := cleanStatement(rest[end:])
		if tail == "" {
			return statement, true
		}
		if strings.HasPrefix(tail, "(") {
			_, after, err := extractBalanced(tail)
			if err != nil {
				return "", false
			}
			tail = cleanStatement(after)
			if tail == "" {
				return statement, true
			}
		}
		rest, ok = strings.CutPrefix(tail, ".")
		if !ok {
			return "", false
		}
	}
}
func (d *Driver) Run(ctx context.Context, cfg model.Config, req model.QueryRequest) (model.QueryResult, error) {
	return d.RunTracked(ctx, cfg, req, &model.CancelToken{})
}

func shellHelper(statement string) string {
	words := strings.Fields(strings.TrimRight(strings.TrimSpace(statement), ";"))
	if len(words) != 2 || words[0] != "show" {
		return ""
	}
	switch words[1] {
	case "collections", "tables":
		return "db.getCollectionNames()"
	case "dbs", "databases":
		return "db.getMongo().getDBNames()"
	default:
		return ""
	}
}

func (d *Driver) RunTracked(ctx context.Context, cfg model.Config, req model.QueryRequest, token *model.CancelToken) (model.QueryResult, error) {
	return model.RunWithLifecycle(ctx, cfg, func(ctx context.Context) (model.QueryResult, error) {
		tag := "otto:" + core.NewID()
		token.Set(model.QueryHandle{Kind: model.MongoComment, Text: tag})
		if helper := shellHelper(req.Statement); helper != "" {
			req.Statement = helper
		}
		if looksLikeScript(req.Statement) {
			if req.Explain {
				return model.QueryResult{}, invalid("explain requires a supported native find or aggregate")
			}
			if statement, ok := singleDBExpression(req.Statement); ok {
				req.Statement = statement
				return d.runScript(ctx, cfg, req, true)
			}
			return d.runScript(ctx, cfg, req, false)
		}
		statements := splitStatements(req.Statement)
		if len(statements) <= 1 {
			req.Statement = ""
			if len(statements) == 1 {
				req.Statement = statements[0]
			}
			return d.runOne(ctx, cfg, req, tag)
		}
		results := make([]model.QueryResult, 0, len(statements))
		for _, statement := range statements {
			single := req
			single.Statement = statement
			result, err := d.runOne(ctx, cfg, single, tag)
			preview := model.StatementPreview(statement)
			if err != nil {
				results = append(results, model.ErroredBatchEntry(preview, err.Error()))
				break
			}
			result.Statement = &preview
			results = append(results, result)
		}
		return model.FoldBatchResults(results), nil
	})
}
func (d *Driver) runOne(ctx context.Context, cfg model.Config, req model.QueryRequest, tag string) (model.QueryResult, error) {
	statement := req.Statement
	translated := ""
	if looksLikeSQL(statement) {
		var err error
		translated, err = translateSQL(ctx, d.parser, statement)
		if err != nil {
			return model.QueryResult{}, invalid(err.Error())
		}
		statement = translated
	}
	parsed, err := parseCommand(statement)
	if err != nil {
		if translated != "" || strings.HasPrefix(strings.TrimSpace(statement), "{") || req.Explain {
			return model.QueryResult{}, invalid(err.Error())
		}
		return d.runScript(ctx, cfg, req, true)
	}
	dbName, err := selectedDatabase(cfg.ResolvedConfig, req.Node)
	if err != nil {
		return model.QueryResult{}, invalid(err.Error())
	}
	client, release, err := d.client(ctx, cfg)
	if err != nil {
		return model.QueryResult{}, err
	}
	defer release()
	result, err := executeNative(ctx, client.Database(dbName), parsed, req, tag)
	if err != nil {
		return result, upstream(err)
	}
	if translated != "" {
		message := "Translated from SQL → " + translated
		result.Message = &message
	}
	return result, nil
}
func (d *Driver) runScript(ctx context.Context, cfg model.Config, req model.QueryRequest, expression bool) (model.QueryResult, error) {
	if req.ReadOnly {
		return model.QueryResult{}, invalid("read-only execution refuses mongosh scripts and unsupported expressions")
	}
	started := time.Now()
	uri, cleanup, err := mongoshURI(cfg.ResolvedConfig, req.Node)
	if err != nil {
		return model.QueryResult{}, invalid(err.Error())
	}
	defer cleanup()
	selected, _ := selectedDatabase(cfg.ResolvedConfig, req.Node)
	maxRows := uint64(50)
	if req.MaxRows != nil {
		maxRows = *req.MaxRows
	}
	timeout := 30 * time.Minute
	if req.TimeoutMS != nil && *req.TimeoutMS > 0 {
		maxMS := uint64((1<<63 - 1) / int64(time.Millisecond))
		timeout = time.Duration(min(*req.TimeoutMS, maxMS)) * time.Millisecond
	}
	out, err := d.shell.run(ctx, uri, selected, req.Statement, expression, maxRows, timeout)
	if err != nil {
		return model.QueryResult{}, upstream(err)
	}
	result := model.EmptyResult()
	result.Columns = []model.Column{model.NewColumn("output")}
	for _, line := range out.Lines {
		result.Rows = append(result.Rows, []any{line})
	}
	result.Truncated = out.Truncated
	result.Stats = model.QueryStats{DurationMS: uint64(time.Since(started) / time.Millisecond), RowCount: uint64(len(result.Rows))}
	message := "mongosh script finished"
	if expression {
		message = "Executed with mongosh; Extended JSON output"
	}
	result.Message = &message
	return result, nil
}
func mongoshURI(cfg dbconfig.ResolvedConfig, node *string) (string, func(), error) {
	files := []string{}
	cleanup := func() {
		for _, file := range files {
			_ = os.Remove(file)
		}
	}
	write := func(content string) (string, error) {
		file, err := os.CreateTemp("", "otto-mongo-tls-*.pem")
		if err != nil {
			return "", err
		}
		files = append(files, file.Name())
		if err = file.Chmod(0600); err != nil {
			file.Close()
			return "", err
		}
		_, err = file.WriteString(content)
		closeErr := file.Close()
		if err == nil {
			err = closeErr
		}
		return file.Name(), err
	}
	uri := ""
	if full := cfg.ParamString("conn_string"); full != nil {
		uri = *full
		if cfg.Password != nil {
			uri = strings.ReplaceAll(uri, "{secret}", pct(*cfg.Password))
		}
	} else {
		auth := ""
		if cfg.User != nil {
			auth = pct(*cfg.User)
			if cfg.Password != nil {
				auth += ":" + pct(*cfg.Password)
			}
			auth += "@"
		}
		db, _ := selectedDatabase(cfg, node)
		query := []string{}
		if cfg.User != nil {
			source := "admin"
			if value := cfg.ParamString("auth_source"); value != nil {
				source = *value
			}
			query = append(query, "authSource="+pct(source))
		}
		if rs := cfg.ParamString("replica_set"); rs != nil {
			query = append(query, "replicaSet="+pct(*rs))
		}
		if cfg.TLS.Enabled() {
			query = append(query, "tls=true")
			if !cfg.TLS.Verify {
				query = append(query, "tlsAllowInvalidCertificates=true")
			}
			if cfg.TLS.CACert != nil {
				path, err := write(*cfg.TLS.CACert)
				if err != nil {
					cleanup()
					return "", func() {}, err
				}
				query = append(query, "tlsCAFile="+pct(path))
			}
			if cfg.TLS.ClientCert != nil {
				pair := *cfg.TLS.ClientCert
				if cfg.TLS.ClientKey != nil {
					pair += "\n" + *cfg.TLS.ClientKey
				}
				path, err := write(pair)
				if err != nil {
					cleanup()
					return "", func() {}, err
				}
				query = append(query, "tlsCertificateKeyFile="+pct(path))
			}
		}
		uri = "mongodb://" + auth + net.JoinHostPort(strings.Trim(cfg.Host, "[]"), strconv.Itoa(int(cfg.Port))) + "/" + pct(db)
		if len(query) > 0 {
			uri += "?" + strings.Join(query, "&")
		}
	}
	raw := cfg.Params["__socks_port"]
	var port uint64
	if string(raw) != "null" && json.Unmarshal(raw, &port) == nil {
		sep := "?"
		if strings.Contains(uri, "?") {
			sep = "&"
		}
		uri += fmt.Sprintf("%sproxyHost=127.0.0.1&proxyPort=%d", sep, port)
	}
	return uri, cleanup, nil
}

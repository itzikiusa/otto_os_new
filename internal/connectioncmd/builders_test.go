package connectioncmd

import (
	"encoding/json"
	"otto/internal/connectionsrepo"
	"otto/internal/sshplan"
	"reflect"
	"strings"
	"testing"
)

func ptr(s string) *string { return &s }
func conn(k connectionsrepo.ConnectionKind, p string) connectionsrepo.Connection {
	return connectionsrepo.Connection{Kind: k, Params: json.RawMessage(p)}
}
func TestProtocolCommands(t *testing.T) {
	for _, tc := range []struct {
		name    string
		kind    connectionsrepo.ConnectionKind
		params  string
		secret  *string
		program string
		args    []string
		env     [][2]string
		warn    bool
	}{
		{"mysql_password_via_env", connectionsrepo.Mysql, `{"host":"127.0.0.1","port":"3306","user":"root","db":"app_db"}`, ptr("fixture-pw"), "mysql", []string{"-h", "127.0.0.1", "-P", "3306", "-u", "root", "--database=app_db"}, [][2]string{{"MYSQL_PWD", "fixture-pw"}}, false},
		{"postgres_password_via_env_never_argv", connectionsrepo.Postgres, `{"host":"127.0.0.1","port":15432,"user":"otto","db":"shopdb"}`, ptr("fixture-pw"), "psql", []string{"-h", "127.0.0.1", "-p", "15432", "-U", "otto", "-d", "shopdb"}, [][2]string{{"PGPASSWORD", "fixture-pw"}}, false},
		{"postgres_database_alias", connectionsrepo.Postgres, `{"host":"h","database":"fallback"}`, nil, "psql", []string{"-h", "h", "-d", "fallback"}, [][2]string{}, false},
		{"postgres_db_wins_alias", connectionsrepo.Postgres, `{"host":"h","db":"first","database":"second"}`, nil, "psql", []string{"-h", "h", "-d", "first"}, [][2]string{}, false},
		{"redis_password_via_env", connectionsrepo.Redis, `{"host":"r1","port":6380,"db":"2"}`, ptr("fixture-pw"), "redis-cli", []string{"-h", "r1", "-p", "6380", "-n", "2"}, [][2]string{{"REDISCLI_AUTH", "fixture-pw"}}, false},
		{"mongodb_secret_substitution", connectionsrepo.Mongodb, `{"conn_string":"mongodb://app:{secret}@m1:27017/db"}`, ptr("pw@:/% ü"), "mongosh", []string{"mongodb://app:pw%40%3A%2F%25%20%C3%BC@m1:27017/db"}, [][2]string{}, true},
		{"mongodb_literal", connectionsrepo.Mongodb, `{"conn_string":"mongodb://m1/db","jump":"ignored"}`, nil, "mongosh", []string{"mongodb://m1/db"}, [][2]string{}, false},
		{"clickhouse_password_in_argv_warns", connectionsrepo.Clickhouse, `{"host":"ch1","port":9000,"user":"default","db":"analytics"}`, ptr("fixture-pw"), "clickhouse-client", []string{"-h", "ch1", "--port", "9000", "-u", "default", "--password", "fixture-pw", "-d", "analytics"}, [][2]string{}, true},
		{"clickhouse_without_secret_does_not_warn", connectionsrepo.Clickhouse, `{"host":"ch1"}`, nil, "clickhouse-client", []string{"-h", "ch1"}, [][2]string{}, false},
		{"custom_placeholders_and_secret", connectionsrepo.Custom, `{"command_template":"psql -h {host} -p {port} -U {user} --password={secret}","host":"pg1","port":5432,"user":"admin"}`, ptr("fixture-pw"), "psql", []string{"-h", "pg1", "-p", "5432", "-U", "admin", "--password=fixture-pw"}, [][2]string{}, false},
		{"custom_quoted_words", connectionsrepo.Custom, `{"command_template":"kubectl exec -it pod -- sh -c 'tail -f /var/log/app.log'"}`, nil, "kubectl", []string{"exec", "-it", "pod", "--", "sh", "-c", "tail -f /var/log/app.log"}, [][2]string{}, false},
		{"imported_positional_cannot_inject_mysql_option", connectionsrepo.Mysql, `{"host":"h","user":"u","db":"--execute=system id"}`, nil, "mysql", []string{"-h", "h", "-u", "u", "--database=--execute=system id"}, [][2]string{}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, warn, e := BuildCommand(conn(tc.kind, tc.params), tc.secret, sshplan.TerminalOptions{})
			if e != nil || got.Program != tc.program || !reflect.DeepEqual(got.Args, tc.args) || !reflect.DeepEqual(got.Env, tc.env) || got.Cwd != nil || warn != tc.warn {
				t.Fatalf("got %#v warn %v: %v", got, warn, e)
			}
		})
	}
}
func TestMissingRequiredInputsFallBackToLoginShell(t *testing.T) {
	for _, kind := range []connectionsrepo.ConnectionKind{connectionsrepo.SSH, connectionsrepo.Mysql, connectionsrepo.Redis, connectionsrepo.Mongodb, connectionsrepo.Clickhouse, connectionsrepo.Postgres, connectionsrepo.Custom} {
		s, w, e := BuildCommand(conn(kind, `{"user":"u"}`), ptr("fixture-pw"), sshplan.TerminalOptions{Shell: "/outside/bin/zsh"})
		if e != nil || s.Program != "/outside/bin/zsh" || !reflect.DeepEqual(s.Args, []string{"-l"}) || w || len(s.Env) != 0 {
			t.Fatal(kind, s, w, e)
		}
	}
}
func TestSSHDelegatesExactTerminalPlanning(t *testing.T) {
	c := conn(connectionsrepo.SSH, `{"host":"h","user":"u","port":22,"jump":"b","identity_file":"/outside/key"}`)
	opts := sshplan.TerminalOptions{UserConfig: ptr("ServerAliveInterval 99")}
	got, w, e := BuildCommand(c, ptr("unused-secret"), opts)
	want, e2 := sshplan.BuildSSHCommand(c.Params, opts)
	if e != nil || e2 != nil || !reflect.DeepEqual(got, want) || w {
		t.Fatal(got, w, e)
	}
}
func TestJumpWrappingSourceShapeAndRemoteQuoting(t *testing.T) {
	c := conn(connectionsrepo.Mysql, `{"host":"db.internal","port":3306,"user":"root","db":"mydb","jump":"bastion.example.com","identity_file":"/home/me/.ssh/id_rsa"}`)
	s, w, e := BuildCommand(c, ptr("fixture-pw"), sshplan.TerminalOptions{})
	want := []string{"-t", "-o", "StrictHostKeyChecking=accept-new", "-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=2", "-i", "/home/me/.ssh/id_rsa", "bastion.example.com", "--", "mysql", "-h", "db.internal", "-P", "3306", "-u", "root", "-p", "'--database=mydb'"}
	if e != nil || s.Program != "ssh" || !reflect.DeepEqual(s.Args, want) || len(s.Env) != 0 || w {
		t.Fatal(s, w, e)
	}
	s, _, e = BuildCommand(c, nil, sshplan.TerminalOptions{})
	if e != nil {
		t.Fatal(e)
	}
	for _, a := range s.Args {
		if a == "-p" {
			t.Fatal("mysql must not prompt without a stored secret")
		}
	}
	c = conn(connectionsrepo.Clickhouse, `{"host":"ch.internal","user":"a b","db":"x;touch /tmp/fixture","jump":"bastion"}`)
	s, w, e = BuildCommand(c, ptr("p$w'd"), sshplan.TerminalOptions{})
	if e != nil || !w {
		t.Fatal(e)
	}
	at := -1
	for i, a := range s.Args {
		if a == "--" {
			at = i
			break
		}
	}
	if at < 0 {
		t.Fatal(s)
	}
	parsed, e := splitWords(strings.Join(s.Args[at+1:], " "))
	if e != nil || !reflect.DeepEqual(parsed, []string{"clickhouse-client", "-h", "ch.internal", "-u", "a b", "--password", "p$w'd", "-d", "x;touch /tmp/fixture"}) || len(s.Env) != 0 {
		t.Fatal(parsed, e)
	}
	for _, kind := range []connectionsrepo.ConnectionKind{connectionsrepo.Redis, connectionsrepo.Postgres} {
		s, _, e = BuildCommand(conn(kind, `{"host":"h","jump":"b"}`), ptr("fixture-pw"), sshplan.TerminalOptions{})
		if e != nil || s.Program != "ssh" || len(s.Env) != 0 {
			t.Fatal(s, e)
		}
	}
}
func TestCommandErrorsAndDeferredSecretValidation(t *testing.T) {
	for _, tc := range []struct {
		kind         connectionsrepo.ConnectionKind
		params, want string
	}{
		{connectionsrepo.Mongodb, `{"conn_string":"mongodb://app:{secret}@m1/db"}`, "invalid: mongodb conn_string references {secret} but no secret is stored"},
		{connectionsrepo.Custom, `{"command_template":"x {secret}"}`, "invalid: custom command references {secret} but no secret is stored"},
		{connectionsrepo.Custom, `{"command_template":"   "}`, "invalid: custom command is empty"},
		{connectionsrepo.Custom, `{"command_template":"x 'missing"}`, "invalid: custom command parse error: missing closing quote"},
		{connectionsrepo.Mongodb, `{"conn_string":"  --eval=fixture"}`, "invalid: mongodb: param 'conn_string' must not start with '-'"},
		{connectionsrepo.Mysql, `{"host":"h","jump":"-oProxyCommand=x"}`, "invalid: mysql: param 'jump' must not start with '-' or contain whitespace"},
		{connectionsrepo.Redis, `{"host":"h","port":65536}`, "invalid: redis: param 'port' must be a port number"},
	} {
		_, _, e := BuildCommand(conn(tc.kind, tc.params), nil, sshplan.TerminalOptions{})
		if e == nil || e.Error() != tc.want {
			t.Fatal(tc, e)
		}
	}
	for _, tc := range []struct {
		kind   connectionsrepo.ConnectionKind
		params string
	}{{connectionsrepo.Mongodb, `{"conn_string":"mongodb+srv://app:{secret}@m1/db?authSource=admin"}`}, {connectionsrepo.Custom, `{"command_template":"psql -h h -U u {secret}"}`}} {
		if e := Validate(tc.kind, json.RawMessage(tc.params), false); e != nil {
			t.Fatal(e)
		}
	}
	for _, raw := range []string{`{"host":"h","ssh":{"host":"-oProxyCommand=x"}}`, `{"host":"h","ssh":{"host":"bastion","user":"-l"}}`, `{"host":"h","ssh":{"host":"bastion","port":"22"}}`} {
		if e := Validate(connectionsrepo.Mysql, json.RawMessage(raw), false); e == nil {
			t.Fatal("invalid nested tunnel accepted", raw)
		}
	}
	if e := Validate(connectionsrepo.Mysql, json.RawMessage(`{"host":"db","ssh":{"host":"bastion.internal","user":"ec2-user"}}`), false); e != nil {
		t.Fatal(e)
	}
}
func customParams(template string) string {
	b, _ := json.Marshal(map[string]string{"command_template": template})
	return string(b)
}
func TestCustomSortedReplacementAndShellWordsEdges(t *testing.T) {
	for _, tc := range []struct {
		params  string
		program string
		args    []string
	}{
		{`{"command_template":"{a} {b} {n} {obj}","a":"echo","b":true,"n":9007199254740993,"obj":{}}`, "echo", []string{"true", "9007199254740993", "{obj}"}},
		{`{"command_template":"echo {a}","a":"{b}","b":"two"}`, "echo", []string{"two"}},
		{`{"command_template":"echo {a} {b} {c} {d} {e}","a":22.0,"b":1e2,"c":1e-6,"d":1e16,"e":-0}`, "echo", []string{"22.0", "100.0", "1e-6", "1e+16", "-0.0"}},
		{customParams("echo '' \"\" x#literal # comment\nnext"), "echo", []string{"", "", "x#literal", "next"}},
		{customParams("echo a\\\nb \\\nc \\"), "echo", []string{"ab", "c", "\\"}},
		{customParams("echo \"a\\q\\$\\`\\\"\\\\\""), "echo", []string{"a\\q$`\"\\"}},
		{customParams("echo a\rb c"), "echo", []string{"a\rb c"}},
	} {
		s, _, e := BuildCommand(conn(connectionsrepo.Custom, tc.params), nil, sshplan.TerminalOptions{})
		if e != nil || s.Program != tc.program || !reflect.DeepEqual(s.Args, tc.args) {
			t.Fatalf("params %s => %#v: %v", tc.params, s, e)
		}
	}
}
func TestRedisTunneledNoIdentityExactArgs(t *testing.T) {
	c := conn(connectionsrepo.Redis, `{"host":"cache.internal","port":6379,"jump":"bastion.example.com"}`)
	s, w, e := BuildCommand(c, nil, sshplan.TerminalOptions{})
	want := []string{"-t", "-o", "StrictHostKeyChecking=accept-new", "-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=2", "bastion.example.com", "--", "redis-cli", "-h", "cache.internal", "-p", "6379"}
	if e != nil || s.Program != "ssh" || !reflect.DeepEqual(s.Args, want) || w {
		t.Fatal(s, w, e)
	}
}

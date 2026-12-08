package redis

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

func splitArgs(line string) ([][]byte, error) {
	chars := []rune(line)
	var args [][]byte
	var cur []byte
	var quote rune
	token := false
	for i := 0; i < len(chars); i++ {
		c := chars[i]
		if quote != 0 {
			if c == quote {
				if i+1 < len(chars) && !unicode.IsSpace(chars[i+1]) {
					return nil, fmt.Errorf("redis: closing quote must be followed by whitespace")
				}
				quote = 0
				continue
			}
			if c == '\\' && quote == '"' {
				i++
				if i == len(chars) {
					return nil, fmt.Errorf("redis: unclosed quote in command")
				}
				switch chars[i] {
				case 'n':
					cur = append(cur, '\n')
				case 'r':
					cur = append(cur, '\r')
				case 't':
					cur = append(cur, '\t')
				case 'b':
					cur = append(cur, 8)
				case 'a':
					cur = append(cur, 7)
				case 'x':
					if i+2 < len(chars) {
						v, err := strconv.ParseUint(string(chars[i+1:i+3]), 16, 8)
						if err == nil {
							cur = append(cur, byte(v))
							i += 2
							continue
						}
					}
					cur = append(cur, 'x')
				default:
					cur = utf8.AppendRune(cur, chars[i])
				}
				continue
			}
			if c == '\\' && quote == '\'' && i+1 < len(chars) && chars[i+1] == '\'' {
				i++
				cur = append(cur, '\'')
				continue
			}
			cur = utf8.AppendRune(cur, c)
			continue
		}
		switch {
		case c == '"' || c == '\'':
			quote = c
			token = true
		case c == '#' && !token:
			i = len(chars)
		case unicode.IsSpace(c):
			if token {
				args = append(args, append([]byte{}, cur...))
				cur = nil
				token = false
			}
		default:
			cur = utf8.AppendRune(cur, c)
			token = true
		}
	}
	if quote != 0 {
		return nil, fmt.Errorf("redis: unclosed quote in command")
	}
	if token {
		args = append(args, append([]byte{}, cur...))
	}
	return args, nil
}
func upperArg(parts [][]byte, index int) string {
	if index < len(parts) {
		return asciiUpper(string(parts[index]))
	}
	return ""
}
func refuseCommand(parts [][]byte) error {
	name, sub, arg := upperArg(parts, 0), upperArg(parts, 1), upperArg(parts, 2)
	why := ""
	switch name {
	case "SUBSCRIBE", "PSUBSCRIBE", "SSUBSCRIBE", "UNSUBSCRIBE", "PUNSUBSCRIBE", "SUNSUBSCRIBE", "MONITOR", "SYNC", "PSYNC":
		why = "continuous pub/sub, replication, and MONITOR streams are not supported in the request/response console — use a terminal redis-cli session"
	case "RESET", "QUIT", "HELLO", "AUTH":
		why = "connection credentials and protocol are managed by the connection settings"
	case "CLIENT":
		if sub == "REPLY" && (arg == "OFF" || arg == "SKIP") {
			why = "CLIENT REPLY OFF/SKIP suppresses server replies and desynchronizes request/response framing"
		}
		if sub == "TRACKING" && arg == "ON" {
			why = "CLIENT TRACKING ON injects unsolicited invalidation push frames"
		}
	}
	if why == "" {
		return nil
	}
	if name == "CLIENT" {
		name += " " + sub
	}
	return fmt.Errorf("redis: %s is not supported in the console — %s", name, why)
}

// StatementIsReadOnly follows the console parser and source positive allowlists.
func StatementIsReadOnly(statement string) bool {
	for _, line := range strings.Split(statement, "\n") {
		parts, err := splitArgs(strings.TrimSpace(line))
		if err != nil {
			return false
		}
		if len(parts) == 0 {
			continue
		}
		if !commandReadOnly(parts) {
			return false
		}
	}
	return true
}

// StatementUsesKeys recognizes quoted command verbs and conservative malformed input.
func StatementUsesKeys(statement string) bool {
	for _, line := range strings.Split(statement, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		p, err := splitArgs(line)
		if err == nil {
			if len(p) > 0 && asciiUpper(string(p[0])) == "KEYS" {
				return true
			}
		} else {
			head := strings.Fields(strings.Trim(line, "\"'"))
			if len(head) > 0 && asciiUpper(head[0]) == "KEYS" {
				return true
			}
		}
	}
	return false
}
func commandReadOnly(p [][]byte) bool {
	cmd, sub := upperArg(p, 0), upperArg(p, 1)
	if cmd == "ACL" && sub == "LOG" {
		if len(p) == 2 {
			return true
		}
		if len(p) != 3 {
			return false
		}
		_, err := strconv.ParseUint(string(p[2]), 10, 64)
		return err == nil
	}
	if options, ok := readOnlyFamilies[cmd]; ok {
		return listed(options, sub)
	}
	return listed(readOnlyVerbs, cmd) && cmd != ""
}

var readOnlyFamilies = map[string]string{
	"CONFIG": "GET|HELP", "CLIENT": "ID|INFO|LIST|GETNAME|GETREDIR|TRACKINGINFO|HELP", "MEMORY": "USAGE|STATS|DOCTOR|MALLOC-STATS|HELP", "ACL": "WHOAMI|LIST|USERS|GETUSER|CAT|DRYRUN|HELP", "SLOWLOG": "GET|LEN|HELP", "LATENCY": "LATEST|HISTORY|GRAPH|DOCTOR|HISTOGRAM|HELP", "FUNCTION": "LIST|STATS|DUMP|HELP", "SCRIPT": "EXISTS|SHOW|HELP", "CLUSTER": "INFO|NODES|SLOTS|SHARDS|KEYSLOT|MYID|MYSHARDID|LINKS|REPLICAS|SLAVES|COUNTKEYSINSLOT|GETKEYSINSLOT|HELP", "MODULE": "LIST|HELP", "OBJECT": "ENCODING|FREQ|IDLETIME|REFCOUNT|HELP", "XINFO": "CONSUMERS|GROUPS|STREAM|HELP", "PUBSUB": "CHANNELS|NUMSUB|NUMPAT|SHARDCHANNELS|SHARDNUMSUB|HELP", "COMMAND": "|COUNT|DOCS|GETKEYS|GETKEYSANDFLAGS|INFO|LIST|HELP",
}

const readOnlyVerbs = "GET|MGET|STRLEN|GETRANGE|SUBSTR|LCS|EXISTS|TYPE|TTL|PTTL|EXPIRETIME|PEXPIRETIME|KEYS|SCAN|RANDOMKEY|DUMP|SORT_RO|HGET|HMGET|HGETALL|HKEYS|HVALS|HLEN|HEXISTS|HSCAN|HSTRLEN|HRANDFIELD|HTTL|HPTTL|HEXPIRETIME|HPEXPIRETIME|LRANGE|LINDEX|LLEN|LPOS|SMEMBERS|SISMEMBER|SMISMEMBER|SCARD|SSCAN|SRANDMEMBER|SINTER|SINTERCARD|SUNION|SDIFF|ZRANGE|ZREVRANGE|ZRANGEBYSCORE|ZREVRANGEBYSCORE|ZRANGEBYLEX|ZREVRANGEBYLEX|ZSCORE|ZMSCORE|ZRANK|ZREVRANK|ZCARD|ZCOUNT|ZLEXCOUNT|ZSCAN|ZRANDMEMBER|ZINTER|ZINTERCARD|ZUNION|ZDIFF|XLEN|XRANGE|XREVRANGE|XPENDING|XREAD|GETBIT|BITCOUNT|BITPOS|BITFIELD_RO|PFCOUNT|GEOPOS|GEODIST|GEOSEARCH|GEOHASH|GEORADIUS_RO|GEORADIUSBYMEMBER_RO|EVAL_RO|EVALSHA_RO|FCALL_RO|DBSIZE|PING|ECHO|INFO|TIME|ROLE|LASTSAVE|LOLWUT|SELECT|MULTI|EXEC|DISCARD|WATCH|UNWATCH|JSON.GET|JSON.MGET|JSON.TYPE|JSON.STRLEN|JSON.ARRLEN|JSON.OBJLEN|JSON.OBJKEYS|JSON.RESP|FT.SEARCH|FT.AGGREGATE|FT.INFO|FT._LIST|FT.EXPLAIN|FT.EXPLAINCLI|TS.GET|TS.MGET|TS.RANGE|TS.REVRANGE|TS.MRANGE|TS.MREVRANGE|TS.INFO|TS.QUERYINDEX|BF.EXISTS|BF.MEXISTS|BF.INFO|BF.SCANDUMP|CF.EXISTS|CF.MEXISTS|CF.COUNT|CF.INFO|CF.SCANDUMP|CMS.QUERY|CMS.INFO|TOPK.QUERY|TOPK.COUNT|TOPK.LIST|TOPK.INFO|TDIGEST.QUANTILE|TDIGEST.CDF|TDIGEST.RANK|TDIGEST.REVRANK|TDIGEST.BYRANK|TDIGEST.BYREVRANK|TDIGEST.MIN|TDIGEST.MAX|TDIGEST.TRIMMED_MEAN|TDIGEST.INFO"

func listed(list, item string) bool {
	for _, v := range strings.Split(list, "|") {
		if v == item {
			return true
		}
	}
	return false
}
func asciiUpper(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'a' && c <= 'z' {
			b[i] = c - 32
		}
	}
	return string(b)
}

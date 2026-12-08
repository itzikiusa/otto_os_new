package mongodb

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/itzikiusa/otto-plugin-connectors/internal/dbconfig"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"go.mongodb.org/mongo-driver/v2/x/mongo/driver"
	"golang.org/x/net/proxy"
)

func pct(value string) string {
	var b strings.Builder
	for _, c := range []byte(value) {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("-._~", rune(c)) {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}
func selectedDatabase(cfg dbconfig.ResolvedConfig, node *string) (string, error) {
	if node != nil {
		value := strings.TrimSpace(*node)
		if value != "" {
			if scope := model.ParseScope(&value); scope != nil {
				if db := scope.Database(); db != nil {
					return *db, nil
				}
			}
		}
	}
	if cfg.Database != nil && strings.TrimSpace(*cfg.Database) != "" {
		return *cfg.Database, nil
	}
	return "", fmt.Errorf("no database selected for this connection")
}
func clientOptions(cfg dbconfig.ResolvedConfig) (*options.ClientOptions, error) {
	opts := options.Client()
	uri := ""
	if full := cfg.ParamString("conn_string"); full != nil {
		uri = *full
		if cfg.Password != nil {
			uri = strings.ReplaceAll(uri, "{secret}", pct(*cfg.Password))
		}
		opts.ApplyURI(uri)
	} else {
		opts.SetHosts([]string{net.JoinHostPort(strings.Trim(cfg.Host, "[]"), strconv.Itoa(int(cfg.Port)))})
		opts.SetAppName("otto-dbviewer")
		if cfg.User != nil {
			auth := options.Credential{Username: *cfg.User, AuthSource: "admin"}
			if cfg.Password != nil {
				auth.Password = *cfg.Password
				auth.PasswordSet = true
			}
			if source := cfg.ParamString("auth_source"); source != nil {
				auth.AuthSource = *source
			}
			opts.SetAuth(auth)
		}
		if replica := cfg.ParamString("replica_set"); replica != nil {
			opts.SetReplicaSet(*replica)
		}
		if cfg.TLS.Enabled() {
			tlsConfig, err := nativeTLS(cfg.TLS)
			if err != nil {
				return nil, err
			}
			opts.SetTLSConfig(tlsConfig)
		}
	}
	tunnelled := false
	if _, exists := cfg.Params["__socks_port"]; exists {
		tunnelled = true
	}
	var socksPort uint64
	if string(cfg.Params["__socks_port"]) != "null" && json.Unmarshal(cfg.Params["__socks_port"], &socksPort) == nil {
		dialer, err := proxy.SOCKS5("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(int(uint16(socksPort)))), nil, &net.Dialer{})
		if err != nil {
			return nil, err
		}
		contextDialer, ok := dialer.(proxy.ContextDialer)
		if !ok {
			return nil, fmt.Errorf("SOCKS5 dialer is not context capable")
		}
		opts.SetDialer(contextDialer)
	}
	explicitCompressors := false
	if parsed, e := url.Parse(uri); e == nil {
		for key, values := range parsed.Query() {
			if strings.EqualFold(key, "compressors") {
				explicitCompressors = true
				for _, value := range values {
					names := strings.Split(value, ",")
					for i, name := range names {
						names[i] = strings.ToLower(name)
						if names[i] != "zstd" && names[i] != "snappy" && names[i] != "zlib" {
							return nil, fmt.Errorf("Unsupported compressor: %s", names[i])
						}
					}
					opts.SetCompressors(names)
				}
			}
		}
	}
	if opts.Compressors == nil && !explicitCompressors {
		opts.SetCompressors([]string{"zstd", "snappy", "zlib"})
	}
	bound := 8 * time.Second
	if tunnelled {
		bound = 15 * time.Second
	}
	if opts.ConnectTimeout == nil {
		opts.SetConnectTimeout(bound)
	}
	if opts.ServerSelectionTimeout == nil {
		opts.SetServerSelectionTimeout(bound)
	}
	if opts.MaxConnIdleTime == nil {
		opts.SetMaxConnIdleTime(5 * time.Minute)
	}
	if err := opts.Validate(); err != nil {
		return nil, err
	}
	return opts, nil
}
func nativeTLS(cfg dbconfig.TLSConfig) (*tls.Config, error) {
	result := &tls.Config{InsecureSkipVerify: !cfg.Verify, MinVersion: tls.VersionTLS12}
	if cfg.CACert != nil {
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM([]byte(*cfg.CACert)) {
			return nil, fmt.Errorf("invalid MongoDB CA certificate")
		}
		result.RootCAs = pool
	}
	if cfg.ClientCert != nil {
		pair := *cfg.ClientCert
		if cfg.ClientKey != nil {
			pair += "\n" + *cfg.ClientKey
		}
		cert, err := tls.X509KeyPair([]byte(pair), []byte(pair))
		if err != nil {
			return nil, fmt.Errorf("invalid MongoDB client certificate: %w", err)
		}
		result.Certificates = []tls.Certificate{cert}
	}
	return result, nil
}
func probeNative(ctx context.Context, client *mongo.Client) (model.TestResult, error) {
	started := time.Now()
	_, err := client.ListDatabaseNames(ctx, bson.D{})
	if err != nil {
		return model.TestResult{OK: false, Message: err.Error()}, nil
	}
	latency := uint64(time.Since(started) / time.Millisecond)
	return model.TestResult{
		OK: true, LatencyMS: &latency, Message: "connected",
		ServerVersion: probeVersion(ctx, client.Database("admin")),
	}, nil
}

func probeVersion(ctx context.Context, admin *mongo.Database) *string {
	var info bson.D
	if err := admin.RunCommand(ctx, bson.D{{Key: "buildInfo", Value: int32(1)}}).Decode(&info); err != nil {
		return nil
	}
	for _, field := range info {
		if field.Key == "version" {
			if version, ok := field.Value.(string); ok {
				return &version
			}
		}
	}
	return nil
}

func profileProbeFailure(err error) string {
	// SCRAM can wrap the server's command error in a handshake error.
	// Keep the deployed Rust and Go connectivity probes' user message aligned.
	const authenticationFailed = 18
	var command mongo.CommandError
	var handshake driver.Error
	if (errors.As(err, &command) && command.Code == authenticationFailed) ||
		(errors.As(err, &handshake) && handshake.Code == authenticationFailed) {
		return "MongoDB authentication failed. Check the credentials and authentication database.\nCODE: 18 AuthenticationFailed"
	}
	return err.Error()
}

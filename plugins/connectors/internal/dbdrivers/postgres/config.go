package postgres

import (
	"context"
	"crypto/tls"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/itzikiusa/otto-plugin-connectors/internal/dbconfig"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/tlsroots"
)

const acquireTimeout = 10 * time.Second

func configForPool(cfg dbconfig.ResolvedConfig) (*pgxpool.Config, error) {
	return parsePoolConfig(cfg, "sslmode=disable")
}

func parsePoolConfig(cfg dbconfig.ResolvedConfig, defaults string) (*pgxpool.Config, error) {
	// Parse only a constant: credentials/identifiers are assigned as opaque fields,
	// never interpolated into a URI. As in PgConnectOptions::new, unspecified
	// authentication fields retain the native client's PG environment/OS defaults.
	pool, err := pgxpool.ParseConfig(defaults)
	if err != nil {
		return nil, err
	}
	pool.MaxConns = 4
	pool.MinConns = 0
	pool.MaxConnIdleTime = 300 * time.Second
	pool.MaxConnLifetime = 30 * time.Minute
	pool.ConnConfig.Host = cfg.Host
	pool.ConnConfig.Port = cfg.Port
	pool.ConnConfig.ConnectTimeout = acquireTimeout
	pool.ConnConfig.Fallbacks = nil
	if cfg.User != nil && *cfg.User != "" {
		pool.ConnConfig.User = *cfg.User
	}
	if cfg.Password != nil {
		pool.ConnConfig.Password = *cfg.Password
	}
	if cfg.Database != nil && *cfg.Database != "" {
		pool.ConnConfig.Database = *cfg.Database
	}
	// Match sqlx .persistent(false): no server prepared-statement cache survives
	// arbitrary user DDL/session changes. Catalog binds still use native parameters.
	pool.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeExec
	pool.ConnConfig.StatementCacheCapacity = 0
	pool.ConnConfig.DescriptionCacheCapacity = 0
	pool.ConnConfig.TLSConfig = nil
	if cfg.TLS.Enabled() {
		wire := &tls.Config{MinVersion: tls.VersionTLS12, ServerName: cfg.Host, InsecureSkipVerify: true} // source require/prefer defaults
		var extra []byte
		if cfg.TLS.Mode == dbconfig.Required && cfg.TLS.Verify {
			if cfg.TLS.CACert != nil && *cfg.TLS.CACert != "" {
				extra = []byte(*cfg.TLS.CACert)
			} else if env, present := os.LookupEnv("PGSSLROOTCERT"); present {
				// PgConnectOptions::new retains its environment certificate input unless
				// nonempty inline CA material overwrites it. CertificateInput accepts a
				// PEM envelope directly, otherwise reads the exact opaque path.
				trimmed := strings.TrimSpace(env)
				if strings.HasPrefix(trimmed, "-----BEGIN") && strings.HasSuffix(trimmed, "-----") {
					extra = []byte(env)
				} else {
					var e error
					extra, e = os.ReadFile(env)
					if e != nil {
						return nil, fmt.Errorf("read PostgreSQL TLS CA certificate: %w", e)
					}
				}
			}
		}
		roots, e := tlsroots.Pool(extra)
		if e != nil {
			return nil, fmt.Errorf("invalid PostgreSQL TLS CA certificate: %w", e)
		}
		wire.RootCAs = roots
		cert, key := cfg.TLS.ClientCert, cfg.TLS.ClientKey
		if cert != nil && *cert == "" {
			cert = nil
		}
		if key != nil && *key == "" {
			key = nil
		}
		if cert != nil || key != nil {
			if cert == nil || key == nil {
				return nil, fmt.Errorf("PostgreSQL TLS client certificate and private key must be provided together")
			}
			identity, e := tls.X509KeyPair([]byte(*cert), []byte(*key))
			if e != nil {
				return nil, fmt.Errorf("invalid PostgreSQL TLS client identity: %w", e)
			}
			wire.Certificates = []tls.Certificate{identity}
		}
		if cfg.TLS.Mode == dbconfig.Required && cfg.TLS.Verify {
			hostCheckable := cfg.ParamString("__tunnel_host") == nil && (cfg.TLS.ServerName == nil || *cfg.TLS.ServerName == "")
			if hostCheckable {
				wire.InsecureSkipVerify = false
			} else {
				// sqlx has no SNI override surface: explicit server_name/tunnels use
				// VerifyCa (chain-only), not a new host-verification interpretation.
				wire.VerifyConnection = tlsroots.ChainVerifier(roots)
			}
		}
		pool.ConnConfig.TLSConfig = wire
		if cfg.TLS.Mode == dbconfig.Preferred {
			pool.ConnConfig.Fallbacks = []*pgconn.FallbackConfig{{Host: cfg.Host, Port: cfg.Port, TLSConfig: nil}}
		}
	}
	tz := cfg.ParamString("timezone")
	pool.AfterConnect = func(ctx context.Context, conn *pgx.Conn) error {
		if tz != nil && *tz != "" {
			_, _ = conn.Exec(ctx, "SET TIME ZONE '"+strings.ReplaceAll(*tz, "'", "''")+"'")
		}
		return nil
	}
	return pool, nil
}

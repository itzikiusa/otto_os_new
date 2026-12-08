package daemon

import (
	"strings"

	"otto/internal/core"
	"otto/internal/dbdrivers/model"
	"otto/internal/dbdrivers/redis"
	"otto/internal/dbdrivers/redisworker"
)

const (
	envConnectorsRedisRuntime      = "OTTO_CONNECTORS_REDIS_RUNTIME"
	envConnectorsRedisWorker       = "OTTO_CONNECTORS_REDIS_WORKER"
	envConnectorsRedisWorkerSHA256 = "OTTO_CONNECTORS_REDIS_WORKER_SHA256"
)

// composeRedisDriver selects the installed otto-plugin-connectors --redis-driver
// worker boundary when explicitly enabled via BootOptions or OTTO_CONNECTORS_REDIS_RUNTIME=1,
// preserving existing in-process redis.New() behavior when unconfigured.
func composeRedisDriver(options BootOptions) (model.Driver, func() error, error) {
	lookup := lookupEnvFrom(options.Environment)
	envEnabled, _ := lookup(envConnectorsRedisRuntime)
	workerPath := strings.TrimSpace(options.RedisWorkerPath)
	if workerPath == "" {
		if v, ok := lookup(envConnectorsRedisWorker); ok {
			workerPath = strings.TrimSpace(v)
		}
	}
	workerSHA := strings.TrimSpace(options.RedisWorkerSHA256)
	if workerSHA == "" {
		if v, ok := lookup(envConnectorsRedisWorkerSHA256); ok {
			workerSHA = strings.TrimSpace(v)
		}
	}

	useWorker := options.redisWorkerStart != nil || options.RedisWorkerPath != "" || strings.TrimSpace(envEnabled) == "1"
	if useWorker {
		if options.redisWorkerStart == nil && workerPath == "" {
			return nil, nil, core.Error{
				Kind:   core.Invalid,
				Detail: "OTTO_CONNECTORS_REDIS_RUNTIME=1 requires an absolute OTTO_CONNECTORS_REDIS_WORKER executable path",
			}
		}
		drv, err := redisworker.New(redisworker.Options{
			Executable:     workerPath,
			ExpectedSHA256: workerSHA,
			Start:          options.redisWorkerStart,
		})
		if err != nil {
			return nil, nil, err
		}
		return drv, drv.Shutdown, nil
	}

	red, err := redis.New()
	if err != nil {
		return nil, nil, err
	}
	return red, nil, nil
}

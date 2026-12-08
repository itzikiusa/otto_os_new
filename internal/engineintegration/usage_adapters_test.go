//go:build otto_clickhouse_interop

package engineintegration

import (
	"context"
	"encoding/json"
	"errors"
	"otto/internal/daemon"
	"otto/internal/usage"
	"otto/internal/usage/tailer"
)

type isolatedUsageInstaller struct{}

func (isolatedUsageInstaller) Install(context.Context, string) (usage.InstallOutput, error) {
	return usage.InstallOutput{}, errors.New("isolated fixture installer unavailable")
}

type isolatedUsageClock struct{}

func (isolatedUsageClock) Wait(ctx context.Context, _ uint64) bool { <-ctx.Done(); return false }

type isolatedUsageWatch struct{ owned byte }

func (*isolatedUsageWatch) EnsureRoots([]string) {}
func (*isolatedUsageWatch) Close() error         { return nil }
func isolatedUsageAdapters(home string) *daemon.UsageAdapters {
	return &daemon.UsageAdapters{
		Engine: usage.EngineOptions{
			Locate: func(*string) (string, error) { return "", nil },
			Installer: &usage.InstallOptions{Runner: isolatedUsageInstaller{}, Home: func() (string, error) {
				if home == "" {
					return "", errors.New("private HOME required")
				}
				return home, nil
			}},
			CCUsage: &usage.CCUsageOptions{FindNPX: func() string { return "" }, Run: func(context.Context, string, []string) (json.RawMessage, error) {
				return nil, errors.New("isolated fixture ccusage unavailable")
			}},
		},
		WatchFactory: func(func(tailer.WatchBatch)) (tailer.WatchStream, error) { return &isolatedUsageWatch{}, nil },
		Clock:        isolatedUsageClock{}, SamplerFactory: func() (usage.RuntimeSampler, error) {
			return nil, errors.New("isolated fixture native sampler unavailable")
		},
	}
}

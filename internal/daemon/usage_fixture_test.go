package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"otto/internal/usage"
	"otto/internal/usage/tailer"
	"testing"
)

type privateUsageInstaller struct{}

func (privateUsageInstaller) Install(context.Context, string) (usage.InstallOutput, error) {
	return usage.InstallOutput{}, errors.New("private fixture does not execute installers")
}

type privateUsageClock struct{}

func (privateUsageClock) Wait(ctx context.Context, _ uint64) bool { <-ctx.Done(); return false }

type privateUsageWatch struct{ owned byte }

func (*privateUsageWatch) EnsureRoots([]string) {}
func (*privateUsageWatch) Close() error         { return nil }

func privateUsageAdapters(home func() (string, bool)) *UsageAdapters {
	return &UsageAdapters{
		Engine: usage.EngineOptions{
			Locate: func(*string) (string, error) { return "", nil },
			Installer: &usage.InstallOptions{Runner: privateUsageInstaller{}, Home: func() (string, error) {
				h, ok := home()
				if !ok || h == "" {
					return "", errors.New("private fixture HOME unavailable")
				}
				return h, nil
			}},
			CCUsage: &usage.CCUsageOptions{FindNPX: func() string { return "" }, Run: func(context.Context, string, []string) (json.RawMessage, error) {
				return nil, errors.New("private fixture does not execute ccusage")
			}},
		},
		WatchFactory: func(func(tailer.WatchBatch)) (tailer.WatchStream, error) { return &privateUsageWatch{}, nil },
		Clock:        privateUsageClock{}, SamplerFactory: func() (usage.RuntimeSampler, error) {
			return nil, errors.New("private fixture native sampler unavailable")
		},
	}
}
func privateFixtureFacts(t *testing.T) BootOptions {
	t.Helper()
	o := fixtureBootOptions()
	home := t.TempDir()
	o.Backup = &BackupAdapters{GitBinary: home + "/never-execute-private-backup-git", Environment: []string{"HOME=" + home, "PATH="}}
	o.Home = func() (string, bool) { return home, true }
	base := o.ProviderHost.LookupEnv
	o.ProviderHost.LookupEnv = func(key string) (string, bool) {
		if key == "HOME" {
			return o.Home()
		}
		return base(key)
	}
	return o
}
func privateFixtureBootOptions(t *testing.T) BootOptions {
	t.Helper()
	o := privateFixtureFacts(t)
	o.Usage = privateUsageAdapters(o.Home)
	o.Kubernetes = privateKubernetesAdapters(t, o.Home)
	o.Browser = privateBrowserAdapters(t)
	return o
}

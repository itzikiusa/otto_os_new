package daemon

import (
	"os"
	"otto/internal/netguard"
	"otto/internal/sqlast"
	"strings"
)

// BrowserAdapters supplies captured process discovery inputs only. It cannot
// override the shared parser, guard, credentials, authorization or state.
// Nil Env snapshots the host environment at boot; explicit empty disables it.
// Nil FixedBins retains source defaults; explicit empty disables those paths.
type BrowserAdapters struct {
	Env              []string
	FixedBins        []string
	ConfiguredBinary *string
}

func cloneBrowserAdapters(in *BrowserAdapters) *BrowserAdapters {
	if in == nil {
		return nil
	}
	out := *in
	if in.Env != nil {
		out.Env = append([]string{}, in.Env...)
	}
	if in.FixedBins != nil {
		out.FixedBins = append([]string{}, in.FixedBins...)
	}
	if in.ConfiguredBinary != nil {
		value := *in.ConfiguredBinary
		out.ConfiguredBinary = &value
	}
	return &out
}

// browserOpts borrows the composition root's exact HOME/parser/guard. It captures
// OTTO_LIGHTPANDA_BIN like source boot/build.rs, without performing discovery.
func browserOpts(adapters *BrowserAdapters, home string, parser sqlast.HTMLParser, guard *netguard.Guard) browserHostOptions {
	in := cloneBrowserAdapters(adapters)
	if in == nil {
		in = &BrowserAdapters{}
	}
	if in.Env == nil {
		in.Env = append([]string{}, os.Environ()...)
	}
	if in.ConfiguredBinary == nil {
		for i := len(in.Env) - 1; i >= 0; i-- {
			if value, ok := strings.CutPrefix(in.Env[i], "OTTO_LIGHTPANDA_BIN="); ok {
				in.ConfiguredBinary = &value
				break
			}
		}
	}
	return browserHostOptions{Home: home, Environment: in.Env, FixedBins: in.FixedBins, ConfiguredBinary: in.ConfiguredBinary, Parser: parser, Guard: guard}
}

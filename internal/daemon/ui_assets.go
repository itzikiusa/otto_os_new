package daemon

import (
	"errors"
	"fmt"
	"log/slog"
	"os"

	"otto/internal/spa"
)

// openUIAssets runs only during owned boot. An embedded loader can be supplied
// later at the binary boundary without making UI output a daemon compile input.
func openUIAssets(options BootOptions, logger *slog.Logger) (spa.AssetLoader, func(), error) {
	if options.Assets != nil {
		return options.Assets, nil, nil
	}
	directory := options.UIAssetDir
	explicit := directory != ""
	if !explicit {
		if configured, present := os.LookupEnv("OTTO_UI_DIST_DIR"); present {
			directory = configured
			explicit = true
		} else {
			directory = "ui/dist"
		}
	}
	assets, err := spa.NewDirectory(directory)
	if err != nil {
		if !explicit && errors.Is(err, os.ErrNotExist) {
			return nil, nil, nil
		}
		return nil, nil, fmt.Errorf("open UI assets: %w", err)
	}
	closeAssets := func() {
		if err := assets.Close(); err != nil {
			logger.Warn("close UI assets", "error", err)
		}
	}
	return assets.Load, closeAssets, nil
}

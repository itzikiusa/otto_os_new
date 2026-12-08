package apiclienthttp

import (
	"context"
	"otto/internal/apiclient"
	"time"
)

type cachedGauge struct {
	at    time.Time
	stats apiclient.Storage
}

func (h *handler) storageGauge(ctx context.Context, wid string) (apiclient.Storage, error) {
	h.gaugeMu.Lock()
	cached, ok := h.gauges[wid]
	h.gaugeMu.Unlock()
	if ok && time.Since(cached.at) < time.Minute {
		return cached.stats, nil
	}
	stats, err := h.repo.StorageStats(ctx, wid)
	if err != nil {
		return stats, err
	}
	h.gaugeMu.Lock()
	defer h.gaugeMu.Unlock()
	if h.gauges == nil {
		h.gauges = map[string]cachedGauge{}
	}
	for key, value := range h.gauges {
		if time.Since(value.at) >= time.Minute {
			delete(h.gauges, key)
		}
	}
	h.gauges[wid] = cachedGauge{time.Now(), stats}
	return stats, nil
}
func (h *handler) invalidateGauge(wid string) {
	h.gaugeMu.Lock()
	defer h.gaugeMu.Unlock()
	delete(h.gauges, wid)
}
func (h *handler) pruneStorage(ctx context.Context, wid string) (apiclient.Storage, error) {
	rows, days, keep := h.repo.RetentionSettings(ctx, wid)
	if rows > 0 || days > 0 {
		if _, err := h.repo.PruneHistory(ctx, wid, rows, days); err != nil {
			return apiclient.Storage{}, err
		}
	}
	if keep > 0 {
		ids, err := h.repo.RunAutomationIDs(ctx, wid)
		if err != nil {
			return apiclient.Storage{}, err
		}
		for _, id := range ids {
			if _, err = h.repo.PruneRuns(ctx, wid, id, keep); err != nil {
				return apiclient.Storage{}, err
			}
		}
	}
	h.invalidateGauge(wid)
	return h.storageGauge(ctx, wid)
}

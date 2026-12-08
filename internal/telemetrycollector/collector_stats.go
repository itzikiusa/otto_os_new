package telemetrycollector

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

func readManagedExporterStats(ctx context.Context, endpoint string) (*exporterStats, error) {
	if !strings.HasSuffix(endpoint, "/metrics") {
		return nil, errors.New("invalid collector metrics endpoint")
	}
	client, err := localClient(strings.TrimSuffix(endpoint, "/metrics"))
	if err != nil {
		return nil, err
	}
	defer client.CloseIdleConnections()
	request, err := http.NewRequestWithContext(ctx, "GET", endpoint, nil)
	if err != nil {
		return nil, err
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, fmt.Errorf("collector metrics HTTP status %d", response.StatusCode)
	}
	raw, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, err
	}
	return parseExporterStats(string(raw)), nil
}
func (c *Collector) ExporterStats(ctx context.Context) (*exporterStats, error) {
	ctx, release, err := c.runtime.admit(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	defer c.runtime.jobs.Done()
	return readManagedExporterStats(ctx, c.endpoints.Metrics)
}

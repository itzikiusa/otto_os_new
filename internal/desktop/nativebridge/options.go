package nativebridge

import (
	"fmt"
	"net/url"
	"otto/internal/desktop/bridge"
	"strconv"
	"strings"
)

// HostOptions contains application-owned configuration. APIOrigin advertises
// the daemon actually started/owned by the host; no page argument can set it.
type HostOptions struct{ APIOrigin string }

func validateOptions(options HostOptions) error {
	if options.APIOrigin == "" {
		return nil
	}
	value, err := url.Parse(options.APIOrigin)
	if err != nil {
		return fmt.Errorf("invalid native API origin")
	}
	if (value.Scheme != "http" && value.Scheme != "https") || value.Host == "" || value.Hostname() == "" || value.User != nil || value.Opaque != "" || value.Path != "" || value.RawQuery != "" || value.ForceQuery || value.Fragment != "" || strings.Contains(options.APIOrigin, "#") || strings.HasSuffix(value.Host, ":") {
		return fmt.Errorf("native API origin must be an HTTP(S) origin without credentials, path, query or fragment")
	}
	if port := value.Port(); port != "" {
		if _, err := strconv.ParseUint(port, 10, 16); err != nil {
			return fmt.Errorf("invalid native API origin port")
		}
	}
	return nil
}
func newHostWithOptions(services bridge.Services, driver nativeDriver, options HostOptions) (*Host, error) {
	if err := validateOptions(options); err != nil {
		return nil, err
	}
	host := newHost(services, driver)
	host.apiOrigin = options.APIOrigin
	return host, nil
}

// NewWithOptions preserves the same host-private API as New, with an explicit
// daemon origin for actual application boot. Bridge-only fixtures may omit it.
func NewWithOptions(services bridge.Services, observer func(SecurityEvent), options HostOptions) (*Host, error) {
	host, err := newHostWithOptions(services, nil, options)
	if err != nil {
		return nil, err
	}
	host.observer = observer
	driver, err := newDriver(host)
	if err != nil {
		host.cancel()
		return nil, err
	}
	host.driver = driver
	return host, nil
}

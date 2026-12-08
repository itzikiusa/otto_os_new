package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/itzikiusa/otto-plugin-connectors/internal/workertelemetry"
)

const maxRegistryVersionsBody = 1024 * 1024

type registryVersionsRequest struct {
	Version       int             `json:"version"`
	ID            uint64          `json:"id"`
	Operation     string          `json:"operation"`
	Telemetry     json.RawMessage `json:"telemetry"`
	URL           string          `json:"url"`
	Addresses     []string        `json:"addresses"`
	SOCKSProxy    *string         `json:"socks_proxy"`
	Username      *string         `json:"username"`
	Password      *string         `json:"password"`
	TLSSkipVerify bool            `json:"tls_skip_verify"`
}

type registryVersionsResponse struct {
	Status int             `json:"status"`
	Body   json.RawMessage `json:"body,omitempty"`
}

func registryTransport(req registryVersionsRequest, target *url.URL) (*http.Transport, error) {
	transport := &http.Transport{
		TLSClientConfig: &tls.Config{
			MinVersion: tls.VersionTLS12,
			// Only the saved Registry profile can set this on the private pipe.
			InsecureSkipVerify: req.TLSSkipVerify,
		},
		DisableKeepAlives:      true,
		MaxResponseHeaderBytes: 64 * 1024,
	}
	dial := (&net.Dialer{}).DialContext
	if req.SOCKSProxy != nil {
		proxy, err := url.Parse(*req.SOCKSProxy)
		if err != nil || proxy.Scheme != "socks5h" || proxy.Hostname() != "127.0.0.1" ||
			proxy.Port() == "" || proxy.User != nil || proxy.Path != "" || proxy.RawQuery != "" ||
			proxy.Fragment != "" || len(req.Addresses) != 0 {
			return nil, errors.New("invalid resolved Registry proxy")
		}
		transport.Proxy = http.ProxyURL(proxy)
		transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
			if address != proxy.Host {
				return nil, errors.New("unexpected Registry proxy destination")
			}
			return dial(ctx, network, address)
		}
		return transport, nil
	}
	if len(req.Addresses) == 0 {
		return nil, errors.New("missing resolved Registry address")
	}
	port := target.Port()
	if port == "" {
		port = "80"
		if target.Scheme == "https" {
			port = "443"
		}
	}
	portNumber, err := strconv.ParseUint(port, 10, 16)
	if err != nil || portNumber == 0 {
		return nil, errors.New("invalid resolved Registry port")
	}
	expected := net.JoinHostPort(target.Hostname(), port)
	for _, address := range req.Addresses {
		// The host has already vetted each address; the worker can only dial
		// those literals and cannot resolve the Registry hostname a second time.
		parsed, err := netip.ParseAddrPort(address)
		if err != nil || parsed.Port() != uint16(portNumber) {
			return nil, errors.New("invalid resolved Registry address")
		}
	}
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		if address != expected {
			return nil, errors.New("unexpected Registry destination")
		}
		var lastErr error
		for _, pinnedAddress := range req.Addresses {
			conn, err := dial(ctx, network, pinnedAddress)
			if err == nil {
				return conn, nil
			}
			lastErr = err
		}
		return nil, lastErr
	}
	return transport, nil
}

func registryVersions(ctx context.Context, req registryVersionsRequest) (registryVersionsResponse, error) {
	var result registryVersionsResponse
	target, err := url.Parse(req.URL)
	if err != nil || (target.Scheme != "http" && target.Scheme != "https") ||
		target.Hostname() == "" || target.User != nil ||
		!strings.Contains(target.EscapedPath(), "/subjects/") || !strings.HasSuffix(target.EscapedPath(), "/versions") {
		return result, errors.New("invalid resolved Registry URL")
	}
	transport, err := registryTransport(req, target)
	if err != nil {
		return result, err
	}
	client := &http.Client{
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	defer client.CloseIdleConnections()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return result, err
	}
	request.Header.Set("Accept", "*/*")
	request.Header.Set("User-Agent", "")
	if req.Username != nil {
		var password string
		if req.Password != nil {
			password = *req.Password
		}
		request.SetBasicAuth(*req.Username, password)
	}
	response, err := client.Do(request)
	if err != nil {
		return result, err
	}
	defer response.Body.Close()
	result.Status = response.StatusCode
	if result.Status < 200 || result.Status >= 300 {
		return result, nil
	}
	if coding := response.Header.Get("Content-Encoding"); coding != "" && coding != "identity" {
		return result, errors.New("unsupported Registry response encoding")
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxRegistryVersionsBody+1))
	if err != nil || len(body) > maxRegistryVersionsBody || !utf8.Valid(body) || !json.Valid(body) {
		return result, errors.New("invalid or oversized Registry versions reply")
	}
	result.Body = body
	return result, nil
}

func serveKafkaSchemaRegistry(input io.Reader, output io.Writer) error {
	// One authorized snapshot and one GET per process. The host owns process
	// cancellation and can discard this attempt before starting a native read.
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 4096), maxFrame)
	if !scanner.Scan() {
		return scanner.Err()
	}
	var req registryVersionsRequest
	if err := json.Unmarshal(scanner.Bytes(), &req); err != nil ||
		req.Version != protocolVersion || req.ID == 0 || req.Operation != "registry_versions" {
		return errors.New("invalid Registry worker frame")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	observation := workertelemetry.Start(req.Telemetry)
	result, err := registryVersions(ctx, req)
	reply := redisResponse{
		Version: protocolVersion, ID: req.ID, Output: result,
		Telemetry: observation.Finish(err == nil),
	}
	if err != nil {
		problem := redisError{Code: "upstream", Detail: "Registry versions read did not complete"}
		reply.Output, reply.Error = nil, &problem
	}
	frame, err := json.Marshal(reply)
	if err != nil {
		return err
	}
	if _, err = output.Write(append(frame, '\n')); err != nil {
		return err
	}
	// Remain alive until the host releases the process. Exiting immediately
	// races the shared transport's stdout reader against child.wait().
	for scanner.Scan() {
	}
	return scanner.Err()
}

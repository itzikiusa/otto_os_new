package proxy

import (
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/proxy"
	"otto/internal/dbdrivers/tlsroots"
)

const maxKafkaFrame = 256 * 1024 * 1024

// ParseBootstrap preserves the source proxy's deliberately simple last-colon
// split. This is separate from librdkafka's bootstrap configuration parser.
func ParseBootstrap(input string) []Endpoint {
	var endpoints []Endpoint
	for _, part := range strings.Split(input, ",") {
		entry := strings.TrimSpace(part)
		if entry == "" {
			continue
		}
		endpoint := Endpoint{Host: entry, Port: 9092}
		if colon := strings.LastIndexByte(entry, ':'); colon > 0 {
			endpoint.Host = entry[:colon]
			port := strings.TrimSpace(entry[colon+1:])
			if strings.HasPrefix(port, "+") {
				port = port[1:]
			}
			if number, err := strconv.ParseUint(port, 10, 16); err == nil {
				endpoint.Port = uint16(number)
			}
		}
		endpoints = append(endpoints, endpoint)
	}
	return endpoints
}

func readKafkaFrameLen(r io.Reader) (int, bool, error) {
	var prefix [4]byte
	if _, err := io.ReadFull(r, prefix[:]); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return 0, false, nil
		}
		return 0, false, err
	}
	length := int32(binary.BigEndian.Uint32(prefix[:]))
	if length < 0 || length > maxKafkaFrame {
		return 0, false, errors.New("kafka frame length out of range")
	}
	return int(length), true, nil
}

type brokerProxyState struct {
	ctx       context.Context
	cancel    context.CancelFunc
	socksAddr string
	usesTLS   bool
	tlsConfig *tls.Config
	mu        sync.Mutex
	closed    bool
	endpoints map[Endpoint]uint16
	reverse   map[uint16]Endpoint
	listeners []net.Listener
	sockets   map[net.Conn]struct{}
	dialSlots chan struct{}
	wg        sync.WaitGroup
	closeDone chan struct{}
}

func newBrokerProxyState(parent context.Context, socksAddr string, usesTLS bool, config *tls.Config) (*brokerProxyState, error) {
	ctx, cancel := context.WithCancel(parent)
	if usesTLS {
		if config == nil {
			config = &tls.Config{}
		} else {
			config = config.Clone()
		}
		if config.RootCAs == nil {
			roots, err := tlsroots.Pool(nil)
			if err != nil {
				cancel()
				return nil, err
			}
			config.RootCAs = roots
		}
	}
	return &brokerProxyState{ctx: ctx, cancel: cancel, socksAddr: socksAddr, usesTLS: usesTLS, tlsConfig: config,
		endpoints: make(map[Endpoint]uint16), reverse: make(map[uint16]Endpoint), sockets: make(map[net.Conn]struct{}),
		dialSlots: make(chan struct{}, 64), closeDone: make(chan struct{})}, nil
}

func (s *brokerProxyState) close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		<-s.closeDone
		return
	}
	s.closed = true
	s.cancel()
	listeners := append([]net.Listener(nil), s.listeners...)
	sockets := make([]net.Conn, 0, len(s.sockets))
	for socket := range s.sockets {
		sockets = append(sockets, socket)
	}
	s.mu.Unlock()
	for _, listener := range listeners {
		listener.Close()
	}
	for _, socket := range sockets {
		socket.Close()
	}
	s.wg.Wait()
	close(s.closeDone)
}

func (s *brokerProxyState) realEndpoint(port uint16) (Endpoint, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	endpoint, ok := s.reverse[port]
	return endpoint, ok
}

func (s *brokerProxyState) ensureListener(endpoint Endpoint) (uint16, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return 0, net.ErrClosed
	}
	if port, ok := s.endpoints[endpoint]; ok {
		return port, nil
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	port := uint16(listener.Addr().(*net.TCPAddr).Port)
	s.endpoints[endpoint], s.reverse[port] = port, endpoint
	s.listeners = append(s.listeners, listener)
	s.wg.Add(1)
	go s.accept(listener, endpoint)
	return port, nil
}

func (s *brokerProxyState) accept(listener net.Listener, endpoint Endpoint) {
	defer s.wg.Done()
	for {
		client, err := listener.Accept()
		if err != nil {
			return
		}
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			client.Close()
			return
		}
		select {
		case s.dialSlots <- struct{}{}:
			s.sockets[client] = struct{}{}
			s.wg.Add(1)
			s.mu.Unlock()
			go s.handle(client, endpoint)
		default:
			s.mu.Unlock()
			client.Close()
		}
	}
}

func (s *brokerProxyState) handle(client net.Conn, endpoint Endpoint) {
	defer s.wg.Done()
	defer client.Close()
	defer func() { s.mu.Lock(); delete(s.sockets, client); s.mu.Unlock() }()
	var release sync.Once
	releaseSlot := func() { release.Do(func() { <-s.dialSlots }) }
	defer releaseSlot()
	dialer, err := proxy.SOCKS5("tcp4", s.socksAddr, nil, &net.Dialer{})
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(s.ctx, 10*time.Second)
	broker, err := dialer.(proxy.ContextDialer).DialContext(ctx, "tcp", net.JoinHostPort(endpoint.Host, strconv.Itoa(int(endpoint.Port))))
	cancel()
	if err != nil {
		return
	}
	defer broker.Close()
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.sockets[broker] = struct{}{}
	s.mu.Unlock()
	defer func() { s.mu.Lock(); delete(s.sockets, broker); s.mu.Unlock() }()
	var upstream net.Conn = broker
	if s.usesTLS {
		config := s.tlsConfig.Clone()
		config.ServerName = endpoint.Host
		tlsBroker := tls.Client(broker, config)
		// The actual source has independent ten-second SOCKS and TLS windows.
		ctx, cancel = context.WithTimeout(s.ctx, 10*time.Second)
		err = tlsBroker.HandshakeContext(ctx)
		cancel()
		if err != nil {
			return
		}
		upstream = tlsBroker
	}
	releaseSlot()
	s.pump(client, upstream)
}

func writeAll(w io.Writer, data []byte) error {
	for len(data) > 0 {
		n, err := w.Write(data)
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		data = data[n:]
	}
	return nil
}

func streamKafkaFrame(r io.Reader, w io.Writer, length int, head []byte) error {
	var prefix [4]byte
	binary.BigEndian.PutUint32(prefix[:], uint32(length))
	if err := writeAll(w, prefix[:]); err != nil {
		return err
	}
	if err := writeAll(w, head); err != nil {
		return err
	}
	_, err := io.CopyN(w, r, int64(length-len(head)))
	return err
}

func (s *brokerProxyState) pump(client, broker net.Conn) error {
	var mu sync.Mutex
	correlations := make(map[int32]ReqHeader)
	done := make(chan struct{}, 2)
	go func() {
		defer func() { done <- struct{}{} }()
		for {
			length, ok, err := readKafkaFrameLen(client)
			if err != nil || !ok {
				return
			}
			head := make([]byte, min(length, 8))
			if _, err = io.ReadFull(client, head); err != nil {
				return
			}
			if header, ok := ParseRequestHeader(head); ok && (header.APIKey == APIMetadata || header.APIKey == APIFindCoordinator || header.APIKey == APIVersions) {
				mu.Lock()
				correlations[header.CorrelationID] = header
				mu.Unlock()
			}
			if streamKafkaFrame(client, broker, length, head) != nil {
				return
			}
		}
	}()
	go func() {
		defer func() { done <- struct{}{} }()
		for {
			length, ok, err := readKafkaFrameLen(broker)
			if err != nil || !ok {
				return
			}
			head := make([]byte, min(length, 4))
			if _, err = io.ReadFull(broker, head); err != nil {
				return
			}
			var header ReqHeader
			var tracked bool
			if len(head) == 4 {
				id := int32(binary.BigEndian.Uint32(head))
				mu.Lock()
				header, tracked = correlations[id]
				delete(correlations, id)
				mu.Unlock()
			}
			if tracked {
				frame := make([]byte, length)
				copy(frame, head)
				if _, err = io.ReadFull(broker, frame[len(head):]); err != nil {
					return
				}
				frame = s.transformResponse(frame, header.APIKey, header.APIVersion)
				if streamKafkaFrame(nil, client, len(frame), frame) != nil {
					return
				}
			} else if streamKafkaFrame(broker, client, length, head) != nil {
				return
			}
		}
	}()
	<-done
	client.Close()
	broker.Close()
	<-done
	return nil
}

func (s *brokerProxyState) transformResponse(frame []byte, key, version int16) []byte {
	switch {
	case key == APIVersions:
		ClampAPIVersions(frame, IsFlexible(key, version))
	case key == APIMetadata && version <= MetadataMax:
		endpoints, err := MetadataBrokerEndpoints(frame, version)
		if err != nil {
			return frame
		}
		locals := make(map[Endpoint]uint16, len(endpoints))
		for _, endpoint := range endpoints {
			port, err := s.ensureListener(endpoint)
			if err != nil {
				return frame
			}
			locals[endpoint] = port
		}
		out, err := RewriteMetadata(frame, version, func(host string, port uint16) Endpoint { return Endpoint{"127.0.0.1", locals[Endpoint{host, port}]} })
		if err == nil {
			return out
		}
	case key == APIFindCoordinator && version <= FindCoordinatorMax:
		endpoint, err := FindCoordinatorEndpoint(frame, version)
		if err != nil || endpoint == nil {
			return frame
		}
		port, err := s.ensureListener(*endpoint)
		if err != nil {
			return frame
		}
		out, err := RewriteFindCoordinator(frame, version, func(string, uint16) Endpoint { return Endpoint{"127.0.0.1", port} })
		if err == nil {
			return out
		}
	}
	return frame
}

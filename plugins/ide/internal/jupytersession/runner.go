package jupyter

import (
	"crypto/rand"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

//go:embed socket_bridge.py
var bridgeSource string

// The host sends only resolved local plans. Kernel custody, including the child
// group and connection file, remains with the Rust caller in this integration.
type hostPacket struct {
	Kind       string          `json:"kind"`
	ID         uint64          `json:"id"`
	Generation string          `json:"generation"`
	Mode       InterruptMode   `json:"interrupt_mode"`
	Python     string          `json:"transport_python"`
	Lease      string          `json:"lease"`
	PID        int             `json:"kernel_pid"`
	Session    string          `json:"session"`
	Key        string          `json:"key"`
	Ports      map[string]int  `json:"ports"`
	RunID      string          `json:"run_id"`
	Code       string          `json:"code"`
	TimeoutMs  *uint64         `json:"timeout_ms"`
	Value      string          `json:"value"`
	ExecuteID  uint64          `json:"execute_id"`
	Restart    bool            `json:"restart"`
	GraceMs    uint64          `json:"grace_ms"`
	Debug      json.RawMessage `json:"request"`
	ExitCode   *int            `json:"exit_code"`
}

type bridgePacket struct {
	Kind        string         `json:"kind"`
	Version     string         `json:"version,omitempty"`
	ID          string         `json:"id,omitempty"`
	Channel     Channel        `json:"channel,omitempty"`
	HeartbeatID uint64         `json:"heartbeat_id,omitempty"`
	Frames      [][]byte       `json:"frames,omitempty"`
	Failed      bool           `json:"failed,omitempty"`
	Ports       map[string]int `json:"ports,omitempty"`
	Session     string         `json:"session,omitempty"`
}

type hostEvent struct {
	Kind  string `json:"kind"`
	ID    uint64 `json:"id,omitempty"`
	Value any    `json:"value,omitempty"`
}

func packets[T any](r io.Reader, done <-chan struct{}) <-chan T {
	queue := make(chan T, 1)
	go func() {
		defer close(queue)
		for {
			var item T
			if readPacket(r, &item) != nil {
				return
			}
			select {
			case queue <- item:
			case <-done:
				return
			}
		}
	}()
	return queue
}

func uuid() string {
	var bytes [16]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		return ""
	}
	bytes[6] = bytes[6]&0x0f | 0x40
	bytes[8] = bytes[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", bytes[0:4], bytes[4:6], bytes[6:8], bytes[8:10], bytes[10:])
}

// Run is entered only from the verified worker's dedicated local Jupyter mode.
// The opt-in is asserted by the host before it supplies any admitted kernel.
func Run(input io.Reader, output io.Writer) error {
	var prepare hostPacket
	if err := readPacket(input, &prepare); err != nil {
		return err
	}
	if prepare.Kind != "prepare" || prepare.ID != 1 || !filepath.IsAbs(prepare.Python) {
		return errors.New("invalid private Jupyter prepare")
	}
	model, err := NewGeneration(Config{
		GenerationID: prepare.Generation, InterruptMode: prepare.Mode, NewMessageID: uuid,
	})
	if err != nil {
		return err
	}
	bridge := exec.Command(prepare.Python, "-I", "-B", "-c", bridgeSource)
	bridge.Env = append(os.Environ(), fmt.Sprintf("OTTO_JUPYTER_SOCKET_OWNER_PID=%d", os.Getpid())) // The host supplies the private environment.
	bridge.Stderr = io.Discard
	toBridge, err := bridge.StdinPipe()
	if err != nil {
		return err
	}
	fromBridge, err := bridge.StdoutPipe()
	if err != nil {
		_ = toBridge.Close()
		return err
	}
	if err := bridge.Start(); err != nil {
		_ = toBridge.Close()
		_ = fromBridge.Close()
		return err
	}
	defer func() {
		_ = toBridge.Close()
		_ = fromBridge.Close()
		_ = bridge.Process.Kill()
		_ = bridge.Wait()
	}()
	var hello bridgePacket
	if err := readPacket(fromBridge, &hello); err != nil || hello.Kind != "prepared" || hello.Version == "" {
		return errors.New("trusted Jupyter socket bridge unavailable")
	}
	if _, err := model.Prepare(prepare.ID, hello.Version); err != nil {
		return err
	}
	if err := writePacket(output, hostEvent{"prepared", 1, map[string]any{"protocol": 1, "pyzmq_version": hello.Version, "bridge_pid": bridge.Process.Pid}}); err != nil {
		return err
	}
	return runGeneration(model, input, output, toBridge, fromBridge)
}

func runGeneration(model *Generation, host io.Reader, output io.Writer, toBridge io.Writer, fromBridge io.Reader) error {
	done := make(chan struct{})
	defer close(done)
	hostInput := packets[hostPacket](host, done)
	bridgeInput := packets[bridgePacket](fromBridge, done)
	bridgeOutput := make(chan bridgePacket)
	bridgeError := make(chan error, 1)
	go func(out <-chan bridgePacket, failures chan<- error) {
		for {
			select {
			case item := <-out:
				if err := writePacket(toBridge, item); err != nil {
					failures <- err
					return
				}
			case <-done:
				return
			}
		}
	}(bridgeOutput, bridgeError)

	var pending []bridgePacket
	var lease string
	var opening bool
	var timer *time.Timer
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	emit := func(effects []Effect) error {
		for _, effect := range effects {
			switch value := effect.(type) {
			case Write:
				pending = append(pending, bridgePacket{
					Kind: "send", ID: value.MessageID, Channel: value.Channel,
					HeartbeatID: value.HeartbeatID, Frames: value.Frames,
				})
			case Action:
				switch value.Kind {
				case AllowKernelExec:
					// The Rust owner already holds its own child handle and lease.
				case ResetHeartbeat:
					pending = append(pending, bridgePacket{Kind: "reset_hb"})
				case SignalKernel, CleanResources:
					if err := writePacket(output, hostEvent{string(value.Kind), 0, value}); err != nil {
						return err
					}
				default:
					return errors.New("unexpected Go Jupyter process-owner action")
				}
			case Notice:
				if err := writePacket(output, hostEvent{value.Kind, value.Request, value.Value}); err != nil {
					return err
				}
			}
		}
		return nil
	}

	for {
		var send chan bridgePacket
		var next bridgePacket
		if len(pending) != 0 {
			send, next = bridgeOutput, pending[0]
		}
		// Backpressure host commands before the bridge can accumulate a queue.
		// The bridge read path remains active while a write is pending.
		commands := hostInput
		if len(pending) >= 8 && bridgeInput != nil {
			commands = nil
		}
		var tick <-chan time.Time
		if timer != nil {
			timer.Stop()
			timer = nil
		}
		if due := model.NextDeadline(); !due.IsZero() {
			timer = time.NewTimer(time.Until(due))
			tick = timer.C
		}
		var effects []Effect
		var err error
		select {
		case send <- next:
			pending[0] = bridgePacket{}
			pending = pending[1:]
			continue
		case request, ok := <-commands:
			if !ok {
				return nil
			}
			if request.Kind == "open" {
				if lease != "" || opening || request.ID != 2 || request.Lease == "" {
					return errors.New("Jupyter generation already opened")
				}
				if err := model.Start(2, 1); err != nil {
					return err
				}
				if _, err := model.KernelSpawned(LaunchLease{request.Lease, request.PID, request.PID}, request.Session, request.Key, time.Now()); err != nil {
					return err
				}
				if _, err := model.RegisterGroup(3, 2, request.Lease); err != nil {
					return err
				}
				pending = append(pending, bridgePacket{Kind: "open", Ports: request.Ports, Session: request.Session})
				lease, opening = request.Lease, true
				continue
			}
			if lease == "" || request.Lease != lease {
				return errors.New("Jupyter command outside the active lease")
			}
			effects, err = dispatch(model, request, time.Now())
			if err != nil {
				if err := writePacket(output, hostEvent{"command_failed", request.ID, err.Error()}); err != nil {
					return err
				}
				continue
			}
		case packet, ok := <-bridgeInput:
			if !ok {
				bridgeInput, bridgeError, bridgeOutput, pending = nil, nil, nil, nil
				if lease == "" {
					return errors.New("Jupyter socket bridge closed before launch")
				}
				effects = model.TransportLost(lease)
				break
			}
			now := time.Now()
			switch packet.Kind {
			case "opened":
				if !opening {
					return errors.New("unexpected Jupyter bridge open acknowledgement")
				}
				opening = false
				effects, err = model.Connected(lease, now)
			case "sent":
				if packet.HeartbeatID != 0 {
					if packet.Failed {
						effects = model.Heartbeat(lease, packet.HeartbeatID, false, now)
					}
				} else {
					var failure error
					if packet.Failed {
						failure = errors.New("Jupyter socket rejected send")
					}
					effects = model.CompleteSend(lease, packet.ID, failure, now)
				}
			case "message":
				if packet.Channel == Heartbeat {
					effects = model.Heartbeat(lease, packet.HeartbeatID, true, now)
				} else {
					effects = model.Receive(model.config.GenerationID, lease, packet.Channel, packet.Frames, now)
				}
			default:
				return errors.New("unknown Jupyter bridge response")
			}
		case <-bridgeError:
			bridgeInput, bridgeError, bridgeOutput, pending = nil, nil, nil, nil
			if lease == "" {
				return errors.New("Jupyter socket bridge unavailable")
			}
			effects = model.TransportLost(lease)
		case <-tick:
			effects = model.Advance(time.Now())
		}
		if err != nil {
			return err
		}
		if err := emit(effects); err != nil {
			return err
		}
		if model.Phase() == Stopped {
			return nil
		}
	}
}

func dispatch(model *Generation, packet hostPacket, now time.Time) ([]Effect, error) {
	switch packet.Kind {
	case "execute":
		var timeout *time.Duration
		if packet.TimeoutMs != nil {
			if *packet.TimeoutMs == 0 || *packet.TimeoutMs > 3_600_000 {
				return nil, errors.New("Jupyter execute timeout out of range")
			}
			duration := time.Duration(*packet.TimeoutMs) * time.Millisecond
			timeout = &duration
		}
		return model.Execute(packet.ID, packet.RunID, packet.Code, timeout, now)
	case "cancel_wait":
		return model.CancelWait(packet.ID, packet.ExecuteID)
	case "input":
		return model.Input(packet.ID, packet.Value, now)
	case "interrupt":
		return model.Interrupt(packet.ID, now)
	case "debug":
		timeout := debugTimeout
		if packet.TimeoutMs != nil && *packet.TimeoutMs <= 3_600_000 {
			timeout = time.Duration(*packet.TimeoutMs) * time.Millisecond
		}
		return model.Debug(packet.ID, packet.Debug, timeout, now)
	case "stop":
		grace := 3 * time.Second
		if packet.Restart {
			grace = 5 * time.Second
		}
		if packet.GraceMs != 0 && packet.GraceMs <= 3_600_000 {
			grace = time.Duration(packet.GraceMs) * time.Millisecond
		}
		return model.Stop(packet.ID, packet.Restart, grace, now)
	case "kernel_exited":
		return model.KernelExited(packet.Lease, packet.ExitCode, false), nil
	case "cleaned":
		return model.Cleaned(packet.Lease), nil
	default:
		return nil, errors.New("unknown private Jupyter command")
	}
}

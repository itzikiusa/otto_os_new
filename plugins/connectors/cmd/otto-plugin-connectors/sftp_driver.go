package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"unicode/utf8"

	"github.com/itzikiusa/otto-plugin-connectors/internal/core"
	"github.com/itzikiusa/otto-plugin-connectors/internal/sftp"
	"github.com/itzikiusa/otto-plugin-connectors/internal/workertelemetry"
)

const sftpConcurrency = 16

// Only a resolved profile reaches the private worker. Access checks and
// matching each operation to the current actor remain with the Rust host.
type sftpProfile struct {
	Actor        string  `json:"actor"`
	Connection   string  `json:"connection"`
	Host         string  `json:"host"`
	Port         *uint16 `json:"port"`
	User         *string `json:"user"`
	IdentityFile *string `json:"identity_file"`
	Jump         *string `json:"jump"`
}

type sftpRequest struct {
	Version    int             `json:"version"`
	ID         uint64          `json:"id"`
	Operation  string          `json:"operation"`
	Profile    *sftpProfile    `json:"profile"`
	Path       string          `json:"path"`
	To         string          `json:"to"`
	TransferID string          `json:"transfer_id"`
	Telemetry  json.RawMessage `json:"telemetry"`
}

type sftpReply struct {
	Version   int                          `json:"version"`
	ID        uint64                       `json:"id"`
	Output    any                          `json:"output,omitempty"`
	Error     *sftpProblem                 `json:"error,omitempty"`
	Telemetry *workertelemetry.Measurement `json:"telemetry,omitempty"`
}

type sftpProblem struct {
	Code   string `json:"code"`
	Detail string `json:"detail"`
}

type sftpStageResult struct {
	Error *sftpProblem `json:"error,omitempty"`
}

func sftpError(err error) *sftpProblem {
	var domain core.Error
	if !errors.As(err, &domain) {
		domain = core.Error{Kind: core.Upstream, Detail: err.Error()}
	}
	return &sftpProblem{Code: domain.Code(), Detail: domain.Detail}
}

type sftpListing struct {
	Path      string       `json:"path"`
	Entries   []sftp.Entry `json:"entries"`
	Truncated bool         `json:"truncated"`
}

type sftpPreview struct {
	Text      string `json:"text"`
	Binary    bool   `json:"binary"`
	Truncated bool   `json:"truncated"`
}

func (r sftpRequest) run(ctx context.Context, pool *sftp.Pool) (any, error) {
	profile := r.Profile
	if profile == nil || profile.Actor == "" || profile.Connection == "" {
		return nil, core.Error{Kind: core.Invalid, Detail: "missing resolved SFTP profile"}
	}
	lease, err := pool.Acquire(profile.Actor, profile.Connection, sftp.Params{
		Host: profile.Host, Port: profile.Port, User: profile.User, IdentityFile: profile.IdentityFile, Jump: profile.Jump,
	})
	if err != nil {
		return nil, err
	}
	defer lease.Release()
	session := lease.Session
	switch r.Operation {
	case "list":
		path := r.Path
		if path == "" {
			path, err = session.Pwd(ctx)
			if err != nil {
				return nil, err
			}
		}
		entries, truncated, err := session.ListCapped(ctx, path, sftp.MaxListEntries)
		return sftpListing{Path: path, Entries: entries, Truncated: truncated}, err
	case "read":
		return sftpReadPreview(ctx, session, r.Path)
	case "exists":
		return session.Exists(ctx, r.Path)
	case "file_size":
		return session.FileSize(ctx, r.Path)
	case "upload":
		err = session.Upload(ctx, r.Path, r.To)
	case "download":
		err = session.Download(ctx, r.Path, r.To)
	case "publish_no_replace":
		err = session.PublishNoReplace(ctx, r.Path, r.To)
	case "mkdir":
		err = session.Mkdir(ctx, r.Path)
	case "remove":
		err = session.Remove(ctx, r.Path)
	case "rmdir":
		err = session.Rmdir(ctx, r.Path)
	case "rename":
		err = session.Rename(ctx, r.Path, r.To)
	default:
		return nil, core.Error{Kind: core.Invalid, Detail: "unsupported SFTP worker operation"}
	}
	return struct{}{}, err
}

func sftpReadPreview(ctx context.Context, session *sftp.Session, remote string) (sftpPreview, error) {
	if remote == "" {
		return sftpPreview{}, core.Error{Kind: core.Invalid, Detail: "'path' is required"}
	}
	tempDir, err := os.MkdirTemp("", "otto-sftp-read-")
	if err != nil {
		return sftpPreview{}, core.Error{Kind: core.Internal, Detail: "create temp dir: " + err.Error()}
	}
	defer os.RemoveAll(tempDir)
	local := filepath.Join(tempDir, "file")
	// The file can grow between a remote size probe and get. Bound the same
	// fetch that produces the preview, and join it before opening the stage.
	stopped, err := session.DownloadPrefix(ctx, remote, local, sftp.ReadCap)
	if err != nil {
		return sftpPreview{}, err
	}
	file, err := os.Open(local)
	if err != nil {
		return sftpPreview{}, core.Error{Kind: core.Invalid, Detail: "read file: " + err.Error()}
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, sftp.ReadCap+1))
	if err != nil {
		return sftpPreview{}, core.Error{Kind: core.Invalid, Detail: "read file: " + err.Error()}
	}
	truncated := len(data) > sftp.ReadCap
	data = data[:min(len(data), sftp.ReadCap)]
	for i := 0; i < len(data); {
		r, width := utf8.DecodeRune(data[i:])
		if r == utf8.RuneError && width == 1 {
			if truncated && !utf8.FullRune(data[i:]) {
				return sftpPreview{Text: string(data[:i]), Truncated: true}, nil
			}
			return sftpPreview{Binary: true, Truncated: stopped || truncated}, nil
		}
		i += width
	}
	return sftpPreview{Text: string(data), Truncated: stopped || truncated}, nil
}

func serveSFTPDriver(input io.Reader, output io.Writer) error {
	return serveSFTPWithPool(input, output, sftp.NewPool(sftp.PoolOptions{}))
}

func serveSFTPWithPool(input io.Reader, output io.Writer, pool *sftp.Pool) error {
	pending := make(map[uint64]context.CancelFunc)
	transfers := make(map[string]context.CancelFunc)
	var requests, writer sync.Mutex
	var running sync.WaitGroup
	var writeErr error
	send := func(reply sftpReply) {
		frame, err := json.Marshal(reply)
		if err != nil || len(frame) >= maxFrame {
			reply.Output = nil
			reply.Error = &sftpProblem{Code: "payload_too_large", Detail: "SFTP worker response exceeds transport limit"}
			frame, _ = json.Marshal(reply)
		}
		writer.Lock()
		defer writer.Unlock()
		if writeErr == nil {
			_, writeErr = output.Write(append(frame, '\n'))
		}
	}

	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 4096), maxFrame)
	var protocolErr error
	for scanner.Scan() {
		var req sftpRequest
		if err := json.Unmarshal(scanner.Bytes(), &req); err != nil || req.Version != protocolVersion || req.ID == 0 {
			protocolErr = errors.New("invalid SFTP worker frame")
			break
		}
		requests.Lock()
		cancel, exists := pending[req.ID]
		if req.Operation == "cancel" {
			if exists {
				cancel()
			}
			requests.Unlock()
			continue
		}
		if req.Operation == "cancel_transfer" {
			if stop := transfers[req.TransferID]; stop != nil {
				stop()
			}
			requests.Unlock()
			send(sftpReply{Version: protocolVersion, ID: req.ID, Output: struct{}{}})
			continue
		}
		if exists {
			requests.Unlock()
			protocolErr = errors.New("duplicate SFTP worker request")
			break
		}
		isTransfer := req.Operation == "upload" || req.Operation == "download"
		alreadyActive := isTransfer && transfers[req.TransferID] != nil
		var problem *sftpProblem
		if len(pending) >= sftpConcurrency {
			problem = &sftpProblem{Code: "upstream", Detail: "SFTP worker is busy"}
		} else if isTransfer && (req.TransferID == "" || len(req.TransferID) > 128 || alreadyActive) {
			problem = &sftpProblem{Code: "invalid", Detail: "invalid or already active SFTP transfer ID"}
		}
		if problem != nil {
			requests.Unlock()
			reply := sftpReply{Version: protocolVersion, ID: req.ID, Error: problem}
			if isTransfer && !alreadyActive {
				reply.Output, reply.Error = sftpStageResult{Error: problem}, nil
			}
			send(reply)
			continue
		}
		ctx, cancel := context.WithCancel(context.Background())
		pending[req.ID] = cancel
		if isTransfer {
			transfers[req.TransferID] = cancel
		}
		requests.Unlock()
		running.Go(func() {
			invocation := workertelemetry.Start(req.Telemetry)
			result, err := req.run(ctx, pool)
			if isTransfer {
				// A typed result confirms the operation returned after reaping its
				// subprocess, including failures and cancellations.
				result = sftpStageResult{}
				if err != nil {
					result = sftpStageResult{Error: sftpError(err)}
					err = nil
				}
			}
			reply := sftpReply{Version: protocolVersion, ID: req.ID, Output: result, Telemetry: invocation.Finish(err == nil)}
			if err != nil {
				reply.Output, reply.Error = nil, sftpError(err)
			}
			requests.Lock()
			delete(pending, req.ID)
			if isTransfer {
				delete(transfers, req.TransferID)
			}
			requests.Unlock()
			cancel()
			send(reply)
		})
	}
	requests.Lock()
	for _, cancel := range pending {
		cancel()
	}
	requests.Unlock()
	running.Wait()
	return errors.Join(protocolErr, scanner.Err(), writeErr, pool.Close(context.Background()))
}

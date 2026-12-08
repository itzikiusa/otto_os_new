package aws

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"otto/internal/awsenv"
	"otto/internal/core"
)

// UploadS3CLIArtifact retains the explicit CLI-managed transfer and its account
// configuration, while binding conditional publication to an exact UploadId.
func (s *Service) UploadS3CLIArtifact(ctx context.Context, a AccountRow, bucket, key string, body io.ReadCloser, length uint64, contentType, region *string, pathStyle, createOnly bool) (uint64, error) {
	return s.uploadS3CLI(ctx, a, bucket, key, body, length, contentType, region, &pathStyle, createOnly)
}

// Only an explicit addressing override creates a private config copy. The
// original profile/config/credentials files and inherited environment remain
// untouched. Let the official CLI edit its own nested configuration syntax.
func (s *Service) s3CLIUploadEnv(ctx context.Context, bin, dir string, env [][2]string, pathStyle *bool) ([][2]string, error) {
	if pathStyle == nil {
		return env, nil
	}
	base := s.runner.baseEnv
	if base == nil {
		base = os.Environ()
	}
	effective := awsenv.ApplyInherited(base, env)
	values := map[string]string{}
	for _, entry := range effective {
		k, v, ok := strings.Cut(entry, "=")
		if ok {
			values[k] = v
		}
	}
	home := values["HOME"]
	if home == "" {
		home = s.home
	}
	config, _ := DiscoveryPaths(home, effective)
	copied := filepath.Join(dir, "config")
	out, err := os.OpenFile(copied, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return nil, internal(err)
	}
	original, readErr := os.Open(config)
	if readErr == nil {
		_, copyErr := io.CopyBuffer(out, original, make([]byte, 64*1024))
		readErr = errors.Join(copyErr, original.Close())
	} else if os.IsNotExist(readErr) {
		readErr = nil
	}
	closeErr := out.Close()
	if err = errors.Join(readErr, closeErr); err != nil {
		return nil, invalid("unable to copy AWS configuration for explicit S3 addressing")
	}
	profile := values["AWS_PROFILE"]
	if profile == "" {
		profile = values["AWS_DEFAULT_PROFILE"]
	}
	if profile == "" {
		profile = "default"
	}
	override := append(append([][2]string{}, env...), [2]string{"AWS_CONFIG_FILE", copied})
	style := "virtual"
	if *pathStyle {
		style = "path"
	}
	if _, err = s.runner.Run(WithLane(ctx, Stream), bin, []string{"configure", "set", "s3.addressing_style", style, "--profile=" + profile}, override, S3UploadTimeout, nil); err != nil {
		return nil, err
	}
	return override, nil
}

func cliS3ServiceCode(stderr string) string {
	const prefix = "An error occurred ("
	_, rest, ok := strings.Cut(stderr, prefix)
	if !ok {
		return ""
	}
	code, _, ok := strings.Cut(rest, ") when calling ")
	if !ok {
		return ""
	}
	return code
}

type s3CLIJSONPayload interface {
	Path() string
	Context() context.Context
	Close() error
}

func (s *Service) uploadS3CLI(ctx context.Context, a AccountRow, bucket, key string, body io.ReadCloser, length uint64, contentType, region *string, pathStyle *bool, createOnly bool) (uint64, error) {
	return s.uploadS3CLIWithPayload(ctx, a, bucket, key, body, length, contentType, region, pathStyle, createOnly, false)
}

func (s *Service) uploadS3CLIWithPayload(ctx context.Context, a AccountRow, bucket, key string, body io.ReadCloser, length uint64, contentType, region *string, pathStyle *bool, createOnly, jsonPayload bool) (sent uint64, err error) {
	if e := ValidateS3Bucket(bucket); e != nil {
		return 0, e
	}
	if e := ValidateS3Key(key); e != nil {
		return 0, e
	}
	if strings.HasSuffix(key, "/") {
		return 0, invalid("the object key ends with '/' — add a file name")
	}
	if body == nil {
		return 0, invalid("upload body is required")
	}
	partSize, e := s3CreateOnlyPartSize(length)
	if e != nil {
		return 0, e
	}
	if jsonPayload && (length > S3UploadCap || pathStyle != nil || createOnly) {
		return 0, invalid("JSON streaming is limited to bounded console uploads")
	}
	if jsonPayload && !s3CLIJSONSupported {
		return 0, invalid("zero-disk S3 streaming requires Darwin or Linux")
	}
	bin, e := s.binary()
	if e != nil {
		return 0, e
	}
	env, e := s.EnvFor(ctx, a, region)
	if e != nil {
		return 0, e
	}
	run, cancel := context.WithTimeout(ctx, S3UploadTimeout)
	source := &s3UploadSource{source: body}
	joined := make(chan struct{})
	stop := context.AfterFunc(run, func() { _ = source.Close(); close(joined) })
	var ownedID string
	var dir string
	var part *os.File
	// RunRaw owns each original child handle/Wait. There is no asynchronous
	// orphan search, inferred identity, or detached cleanup process.
	call := func(callCtx context.Context, args []string) (map[string]any, error) {
		args = append(args, "--output", "json")
		output, e := s.runner.RunRaw(WithLane(callCtx, Stream), bin, args, env, S3UploadTimeout, nil)
		if e != nil {
			return nil, e
		}
		if !output.OK() {
			code := cliS3ServiceCode(output.Stderr)
			if code == "PreconditionFailed" || code == "ConditionalRequestConflict" || code == "409" || code == "412" {
				return nil, core.Error{Kind: core.Conflict, Detail: "S3 conditional publication conflicted with another writer"}
			}
			return nil, ErrorFor(output)
		}
		if len(args) > 1 && args[1] == "abort-multipart-upload" && strings.TrimSpace(output.Stdout) == "" {
			return map[string]any{}, nil
		}
		value, e := ParseStdout(output.Stdout)
		if e != nil {
			return nil, e
		}
		object, ok := value.(map[string]any)
		if !ok {
			return nil, core.Error{Kind: core.Upstream, Detail: "invalid S3 upload response"}
		}
		return object, nil
	}
	callJSON := func(callCtx context.Context, args []string, input any) (map[string]any, error) {
		raw, e := json.Marshal(input)
		if e != nil {
			return nil, internal(e)
		}
		payload, e := newS3CLIJSONPayload(callCtx, dir, raw)
		if e != nil {
			return nil, internal(e)
		}
		args = append(args, "--cli-input-json", "file://"+payload.Path(), "--cli-binary-format", "base64")
		object, callErr := call(payload.Context(), args)
		return object, joinS3CLIUploadError(callErr, payload.Close())
	}
	defer func() {
		cancel()
		if !stop() {
			<-joined
		}
		err = joinS3CLIUploadError(err, source.Close())
		if ownedID != "" {
			cleanup, retire := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			_, cleanupErr := call(cleanup, []string{"s3api", "abort-multipart-upload", "--bucket=" + bucket, "--key=" + key, "--upload-id=" + ownedID})
			retire()
			if cleanupErr != nil {
				err = joinS3CLIUploadError(err, fmt.Errorf("S3 multipart abort failed; remote cleanup is unconfirmed: %w", cleanupErr))
			}
		}
		if part != nil {
			err = joinS3CLIUploadError(err, part.Close())
		}
		if dir != "" {
			err = joinS3CLIUploadError(err, os.RemoveAll(dir))
		}
	}()
	if e = os.MkdirAll(s.dataDir, 0700); e != nil {
		return 0, internal(e)
	}
	dir, e = os.MkdirTemp(s.dataDir, "s3-owned-upload-")
	if e != nil {
		return 0, internal(e)
	}
	env, e = s.s3CLIUploadEnv(run, bin, dir, env, pathStyle)
	if e != nil {
		return 0, e
	}
	if !jsonPayload {
		part, e = os.OpenFile(filepath.Join(dir, "part"), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
		if e != nil {
			return 0, internal(e)
		}
	}
	if length > 0 {
		args := []string{"s3api", "create-multipart-upload", "--bucket=" + bucket, "--key=" + key}
		if ct := uploadContentType(contentType); ct != nil {
			args = append(args, "--content-type="+*ct)
		}
		initialized, e := call(run, args)
		if e != nil {
			if run.Err() != nil {
				return 0, run.Err()
			}
			return 0, e
		}
		ownedID, _ = initialized["UploadId"].(string)
		if ownedID == "" {
			return 0, core.Error{Kind: core.Upstream, Detail: "invalid S3 multipart initiation response; remote cleanup is unconfirmed"}
		}
		parts := make([]map[string]any, 0, (length+partSize-1)/partSize)
		algorithm, _ := initialized["ChecksumAlgorithm"].(string)
		copyBuffer := make([]byte, 64*1024)
		var memoryPart bytes.Buffer
		if jsonPayload {
			memoryPart.Grow(int(min(partSize, length)))
		}
		for offset := uint64(0); offset < length; {
			var destination io.Writer
			if jsonPayload {
				memoryPart.Reset()
				destination = &memoryPart
			} else {
				if e = part.Truncate(0); e != nil {
					return 0, internal(e)
				}
				if _, e = part.Seek(0, io.SeekStart); e != nil {
					return 0, internal(e)
				}
				destination = part
			}
			size := min(partSize, length-offset)
			n, readErr := io.CopyBuffer(struct{ io.Writer }{destination}, io.LimitReader(source, int64(size)), copyBuffer)
			if run.Err() != nil {
				return 0, run.Err()
			}
			if readErr != nil {
				return 0, invalid("upload interrupted: " + readErr.Error())
			}
			if uint64(n) != size {
				return 0, invalid(fmt.Sprintf("upload interrupted: received %d of %d bytes", offset+uint64(n), length))
			}
			args = []string{"s3api", "upload-part", "--bucket=" + bucket, "--key=" + key, "--upload-id=" + ownedID, "--part-number", strconv.Itoa(len(parts) + 1), "--content-length", strconv.FormatUint(size, 10)}
			if !jsonPayload {
				args = []string{"s3api", "upload-part", "--bucket=" + bucket, "--key=" + key, "--upload-id=" + ownedID, "--part-number", strconv.Itoa(len(parts) + 1), "--body", part.Name(), "--content-length", strconv.FormatUint(size, 10)}
			}
			if algorithm != "" {
				args = append(args, "--checksum-algorithm="+algorithm)
			}
			var uploaded map[string]any
			if jsonPayload {
				uploaded, e = callJSON(run, args, map[string]any{"Body": memoryPart.Bytes()})
			} else {
				uploaded, e = call(run, args)
			}
			if e != nil {
				if run.Err() != nil {
					return 0, run.Err()
				}
				return 0, e
			}
			etag, _ := uploaded["ETag"].(string)
			if etag == "" {
				return 0, core.Error{Kind: core.Upstream, Detail: "S3 part response omitted its ETag"}
			}
			entry := map[string]any{"PartNumber": len(parts) + 1, "ETag": etag}
			// Preserve checksums returned by the selected CLI's configured algorithm.
			for _, name := range []string{"ChecksumCRC32", "ChecksumCRC32C", "ChecksumCRC64NVME", "ChecksumSHA1", "ChecksumSHA256", "ChecksumSHA512", "ChecksumMD5", "ChecksumXXHASH64", "ChecksumXXHASH3", "ChecksumXXHASH128"} {
				if value, ok := uploaded[name].(string); ok && value != "" {
					entry[name] = value
				}
			}
			parts = append(parts, entry)
			offset += size
		}
		if e = verifyS3CLISourceEOF(run, source); e != nil {
			return 0, e
		}
		args = []string{"s3api", "complete-multipart-upload", "--bucket=" + bucket, "--key=" + key, "--upload-id=" + ownedID}
		if !jsonPayload {
			manifest, e := json.Marshal(map[string]any{"Parts": parts})
			if e != nil {
				return 0, internal(e)
			}
			path := filepath.Join(dir, "complete.json")
			if e = os.WriteFile(path, manifest, 0600); e != nil {
				return 0, internal(e)
			}
			args = append(args, "--multipart-upload", "file://"+path)
		}
		if createOnly {
			args = append(args, "--if-none-match", "*")
		}
		if checksumType, ok := initialized["ChecksumType"].(string); ok && checksumType != "" {
			args = append(args, "--checksum-type="+checksumType)
		}
		var completed map[string]any
		if jsonPayload {
			completed, e = callJSON(run, args, map[string]any{"MultipartUpload": map[string]any{"Parts": parts}})
		} else {
			completed, e = call(run, args)
		}
		if e != nil {
			if run.Err() != nil {
				return 0, run.Err()
			}
			return 0, e
		}
		if etag, _ := completed["ETag"].(string); etag == "" {
			return 0, core.Error{Kind: core.Upstream, Detail: "S3 multipart completion did not confirm publication"}
		}
		ownedID = ""
	} else {
		if e = verifyS3CLISourceEOF(run, source); e != nil {
			return 0, e
		}
		args := []string{"s3api", "put-object", "--bucket=" + bucket, "--key=" + key, "--content-length", "0"}
		if !jsonPayload {
			args = []string{"s3api", "put-object", "--bucket=" + bucket, "--key=" + key, "--body", part.Name(), "--content-length", "0"}
		}
		if ct := uploadContentType(contentType); ct != nil {
			args = append(args, "--content-type="+*ct)
		}
		if createOnly {
			args = append(args, "--if-none-match", "*")
		}
		var completed map[string]any
		if jsonPayload {
			completed, e = callJSON(run, args, map[string]any{"Body": []byte{}})
		} else {
			completed, e = call(run, args)
		}
		if e != nil {
			return 0, e
		}
		if etag, _ := completed["ETag"].(string); etag == "" {
			return 0, core.Error{Kind: core.Upstream, Detail: "S3 publication omitted its ETag"}
		}
	}
	s.Repo.TouchUsed(run, a.ID)
	return length, nil
}
func verifyS3CLISourceEOF(ctx context.Context, source io.Reader) error {
	var probe [1]byte
	for empty := 0; ; empty++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		n, err := source.Read(probe[:])
		if n > 0 {
			return invalid("upload body is longer than its Content-Length")
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return invalid("upload interrupted: " + err.Error())
		}
		if empty >= 99 {
			return invalid("upload interrupted: " + io.ErrNoProgress.Error())
		}
	}
}
func joinS3CLIUploadError(primary, cleanup error) error {
	if cleanup == nil {
		return primary
	}
	return errors.Join(primary, cleanup)
}

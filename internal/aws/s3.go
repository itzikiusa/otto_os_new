package aws

import (
	"context"
	"errors"
	"fmt"
	"os"
	"otto/internal/chronotime"
	"otto/internal/core"
	"strconv"
	"strings"
	"unicode"
)

func (s *Service) ListS3Buckets(ctx context.Context, a AccountRow, region *string) (S3BucketsResponse, error) {
	return s.ListS3BucketsPaged(ctx, a, S3BucketsQuery{Region: region})
}

func (s *Service) ListS3BucketsPaged(ctx context.Context, a AccountRow, q S3BucketsQuery) (S3BucketsResponse, error) {
	args := []string{"s3api", "list-buckets"}
	if q.Max != nil {
		size := min(max(*q.Max, 1), 1000)
		args = append(args, "--max-buckets", strconv.FormatUint(uint64(size), 10))
	}
	if q.Token != nil && *q.Token != "" {
		// The CLI interprets these prefixes as parameter-file or URL input.
		tokenPrefix := strings.ToLower(strings.TrimLeftFunc(*q.Token, unicode.IsSpace))
		if strings.HasPrefix(tokenPrefix, "file://") || strings.HasPrefix(tokenPrefix, "fileb://") ||
			strings.HasPrefix(tokenPrefix, "http://") || strings.HasPrefix(tokenPrefix, "https://") {
			return S3BucketsResponse{}, invalid("token must not start with file://, fileb://, http://, or https://")
		}
		// Go bucket listing is CLI-only. A native cursor belongs to the native backend.
		if _, native := NativeToken(*q.Token); native {
			return S3BucketsResponse{}, ForeignTokenError()
		}
		args = append(args, "--continuation-token="+*q.Token)
	}
	v, e := s.RunJSON(ctx, a, q.Region, args)
	if e != nil {
		return S3BucketsResponse{}, e
	}
	next := stringPtr(v, "ContinuationToken")
	if next == nil {
		next = stringPtr(v, "NextToken")
	}
	if next != nil && *next == "" {
		next = nil
	}
	return S3BucketsResponse{Buckets: NormalizeS3Buckets(v), NextToken: next}, nil
}

func (s *Service) ListS3Objects(ctx context.Context, a AccountRow, bucket string, q S3ObjectsQuery) (S3ObjectsResponse, error) {
	if e := ValidateS3Bucket(bucket); e != nil {
		return S3ObjectsResponse{}, e
	}
	prefix := ""
	if q.Prefix != nil {
		prefix = *q.Prefix
	}
	max := uint32(500)
	if q.Max != nil {
		max = *q.Max
	}
	if max < 1 {
		max = 1
	}
	if max > 1000 {
		max = 1000
	}
	args := []string{"s3api", "list-objects-v2", "--bucket", bucket, "--delimiter", "/", "--max-items", strconv.FormatUint(uint64(max), 10)}
	if prefix != "" {
		args = append(args, "--prefix", prefix)
	}
	if q.Token != nil && *q.Token != "" {
		args = append(args, "--starting-token", *q.Token)
	}
	v, e := s.RunJSON(ctx, a, q.Region, args)
	if e != nil {
		return S3ObjectsResponse{}, e
	}
	return NormalizeS3Objects(v, prefix), nil
}
func (s *Service) HeadS3(ctx context.Context, a AccountRow, bucket, key string, region *string) (S3Head, error) {
	if e := ValidateS3Bucket(bucket); e != nil {
		return S3Head{}, e
	}
	if e := ValidateS3Key(key); e != nil {
		return S3Head{}, e
	}
	v, e := s.RunJSON(ctx, a, region, []string{"s3api", "head-object", "--bucket", bucket, "--key", key})
	if e != nil {
		return S3Head{}, e
	}
	return NormalizeS3Head(key, v), nil
}
func (s *Service) rangedS3(ctx context.Context, a AccountRow, bucket, key string, max uint64, region *string) ([]byte, S3RangedMeta, error) {
	dir, e := OwnedDir(s.dataDir, "tmp")
	if e != nil {
		return nil, S3RangedMeta{}, e
	}
	path, e := OwnedFile(dir, core.NewID(), "")
	if e != nil {
		return nil, S3RangedMeta{}, e
	}
	defer os.Remove(path)
	out, e := s.Run(ctx, a, region, []string{"s3api", "get-object", "--bucket", bucket, "--key", key, "--range", fmt.Sprintf("bytes=0-%d", max-1), path})
	bytes, _ := os.ReadFile(path)
	if e != nil {
		return nil, S3RangedMeta{}, e
	}
	meta := S3RangedMeta{}
	if v, e := ParseStdout(out.Stdout); e == nil {
		meta = S3RangedMeta{stringPtr(v, "ContentType"), numericU64(mapField(v, "ContentLength")), stringPtr(v, "ContentRange")}
	}
	return bytes, meta, nil
}
func (s *Service) PreviewS3(ctx context.Context, a AccountRow, bucket, key string, maxBytes *uint64, region *string) (S3Preview, error) {
	if e := ValidateS3Bucket(bucket); e != nil {
		return S3Preview{}, e
	}
	if e := ValidateS3Key(key); e != nil {
		return S3Preview{}, e
	}
	max := S3PreviewDefault
	if maxBytes != nil {
		max = *maxBytes
	}
	if max < 1 {
		max = 1
	}
	if max > S3PreviewCap {
		max = S3PreviewCap
	}
	if S3IsText(nil, key) {
		bytes, meta, e := s.rangedS3(ctx, a, bucket, key, max, region)
		if e == nil {
			return S3PreviewBytes(bytes, meta.ContentType, meta.TotalSize(), key), nil
		}
		var typed core.Error
		if !errors.As(e, &typed) || typed.Kind != core.Invalid || !(strings.Contains(typed.Detail, "InvalidRange") || strings.Contains(typed.Detail, "not satisfiable")) {
			return S3Preview{}, e
		}
	}
	head, e := s.HeadS3(ctx, a, bucket, key, region)
	if e != nil {
		return S3Preview{}, e
	}
	if !S3IsText(head.ContentType, key) {
		return S3Preview{ContentType: head.ContentType, Binary: true, Kind: S3PreviewKind(head.ContentType, key), Size: &head.Size}, nil
	}
	if head.Size == 0 {
		return S3PreviewBytes(nil, head.ContentType, &head.Size, key), nil
	}
	bytes, _, e := s.rangedS3(ctx, a, bucket, key, max, region)
	if e != nil {
		return S3Preview{}, e
	}
	return S3PreviewBytes(bytes, head.ContentType, &head.Size, key), nil
}
func (s *Service) S3ObjectExists(ctx context.Context, a AccountRow, bucket, key string, region *string) (bool, error) {
	_, e := s.HeadS3(ctx, a, bucket, key, region)
	if e == nil {
		return true, nil
	}
	var typed core.Error
	if errors.As(e, &typed) && typed.Kind == core.Invalid && (strings.Contains(typed.Detail, "(404)") || strings.Contains(typed.Detail, "Not Found")) {
		return false, nil
	}
	return false, e
}
func (s *Service) DeleteS3(ctx context.Context, a AccountRow, bucket, key string, region *string) error {
	if e := ValidateS3Bucket(bucket); e != nil {
		return e
	}
	if e := ValidateS3Key(key); e != nil {
		return e
	}
	_, e := s.Run(ctx, a, region, []string{"s3api", "delete-object", "--bucket", bucket, "--key", key})
	return e
}
func (s *Service) PresignS3(ctx context.Context, a AccountRow, bucket string, req S3PresignRequest, region *string) (S3PresignResponse, error) {
	if e := ValidateS3Bucket(bucket); e != nil {
		return S3PresignResponse{}, e
	}
	if e := ValidateS3Key(req.Key); e != nil {
		return S3PresignResponse{}, e
	}
	secs := PresignSeconds(req.ExpiresIn)
	out, e := s.Run(ctx, a, region, []string{"s3", "presign", "s3://" + bucket + "/" + req.Key, "--expires-in", strconv.FormatUint(secs, 10)})
	if e != nil {
		return S3PresignResponse{}, e
	}
	url := strings.TrimSpace(out.Stdout)
	if !strings.HasPrefix(url, "http") {
		return S3PresignResponse{}, core.Error{Kind: core.Upstream, Detail: "aws s3 presign returned no URL — check the CLI version (v2 required)"}
	}
	delta, _ := chronotime.DeltaSeconds(int64(secs))
	expiry, e := chronotime.Now().CheckedAdd(delta)
	if e != nil {
		return S3PresignResponse{}, internal(e)
	}
	var warning *string
	if end := s.credentials.ExpiresAt(a.ID); end != nil && end.Before(expiry) {
		date, clock, _ := strings.Cut(end.RFC3339(), "T")
		if len(clock) > 5 {
			clock = clock[:5]
		}
		v := fmt.Sprintf("Signed with temporary credentials: the link stops working when they expire (%s %s UTC), before the requested lifetime", date, clock)
		warning = &v
	}
	return S3PresignResponse{url, expiry, warning}, nil
}

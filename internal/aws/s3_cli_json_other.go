//go:build !darwin && !linux

package aws

import "context"

const s3CLIJSONSupported = false

func newS3CLIJSONPayload(context.Context, string, []byte) (s3CLIJSONPayload, error) {
	return nil, invalid("zero-disk S3 streaming requires Darwin or Linux")
}

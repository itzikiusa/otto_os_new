//go:build !darwin && !linux

package journal

import "errors"

func Scan(Input) (*Index, error) {
	return nil, errors.New("unsupported journal platform")
}

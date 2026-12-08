//go:build !darwin && !linux

package insights

import "fmt"

func privateRawTerminal(int) (func(), error) {
	return nil, fmt.Errorf("private PTY fixture requires Darwin or Linux")
}

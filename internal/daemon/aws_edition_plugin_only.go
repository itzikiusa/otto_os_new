//go:build otto_aws_console_plugin_only

package daemon

import "errors"

const builtinAWSConsoleEditionDisabled = true

func composeBuiltinAWSConsole(awsConsoleOptions) (awsConsoleHandler, error) {
	return nil, errors.New("AWS Console runtime is excluded by the build edition")
}

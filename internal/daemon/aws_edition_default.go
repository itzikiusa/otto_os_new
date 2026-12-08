//go:build !otto_aws_console_plugin_only

package daemon

import "otto/internal/awshttp"

const builtinAWSConsoleEditionDisabled = false

func composeBuiltinAWSConsole(o awsConsoleOptions) (awsConsoleHandler, error) {
	h, err := awshttp.New(awshttp.Options{
		Store: o.admission.Store, Resolve: o.admission.Resolve, Guard: o.admission.Guard,
		Service: o.runtime.service, Installer: o.runtime.installer,
		Events: o.events, Home: o.home, Env: o.environment, EC2ListProjector: o.ec2ListProjector,
	})
	if err != nil {
		return nil, err
	}
	return h, nil
}

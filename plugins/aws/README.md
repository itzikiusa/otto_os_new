# Otto AWS plugin

The UI snapshot contains the AWS page, accounts, service views, and CloudWatch Logs. Athena and Logs use the shared Connectors results grid. [UI build and integration](ui/README.md)

The Go worker implements the AWS account wizard's profile discovery from `crates/otto-aws/src/discover.rs`. It reads the normal AWS config and credentials locations, including their environment overrides. It reports only profile names, region, SSO metadata, role ARN, and source. The host must enforce the existing root-only setup authority before dispatch. The private version-1 worker accepts an empty input object.

Host activation must preserve `AWS_CONFIG_FILE` and `AWS_SHARED_CREDENTIALS_FILE` for this worker when either is configured. Resolve relative override paths against the daemon's working directory before launch. The worker can discover the default files using the existing home-directory environment.

```sh
go test ./...
go vet ./...
go build ./cmd/otto-plugin-aws
```

The worker measures sampled invocations only when the host supplies valid private telemetry metadata. The response adds duration and outcome. Profile discovery runs locally and makes zero AWS calls. Cloud service operations, credentials, and host routing remain in the daemon.

package usage

import (
	"reflect"
	"testing"
	"time"
)

func TestInstallerCommandPreservesLiteralSourceContractWithoutLaunching(t *testing.T) {
	dir := "relative/../installer directory"
	cmd := installerCommand(dir)
	if !reflect.DeepEqual(cmd.Args, []string{"sh", "-c", "curl -fsSL https://clickhouse.com/ | sh"}) || cmd.Dir != dir {
		t.Fatal("installer argv/directory changed", cmd.Args, cmd.Dir)
	}
	if cmd.Env != nil || cmd.Stdin != nil || cmd.Cancel != nil || cmd.WaitDelay != time.Second || cmd.SysProcAttr == nil || !cmd.SysProcAttr.Setpgid {
		t.Fatal("installer environment, stdin, group or pipe delay changed", cmd)
	}
}

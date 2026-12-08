//go:build darwin || linux

package pty

// PreparedStdio is an inert copy of the same final executable, directory and
// complete environment selected for PTY launch. It owns no process or pipes.
type PreparedStdio struct {
	Program string
	Args    []string
	Dir     string
	Env     []string
}

// PrepareStdio shares the existing child-PATH/cwd/environment resolver. Native
// pipe owners must not reinterpret CommandSpec.Env overrides as a full env.
func PrepareStdio(spec CommandSpec) (PreparedStdio, error) {
	cmd, err := prepareCommand(spec)
	if err != nil {
		return PreparedStdio{}, err
	}
	return PreparedStdio{Program: cmd.Path, Args: append([]string{}, cmd.Args[1:]...), Dir: cmd.Dir, Env: append([]string{}, cmd.Env...)}, nil
}

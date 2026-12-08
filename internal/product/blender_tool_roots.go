package product

import (
	"otto/internal/sandbox"
	"otto/internal/sourcetemp"
	"strings"
)

// BlenderToolRoots keeps source OS path presence, including empty or non-UTF8
// HOME and std temporary roots. It is separate from internal capture-file temp.
type BlenderToolRoots struct {
	Home      *string
	Temporary string
}

func CaptureBlenderToolRoots(environment []string) (BlenderToolRoots, error) {
	var roots BlenderToolRoots
	var temporary *string
	for _, entry := range environment {
		key, value, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		switch key {
		case "HOME":
			roots.Home = &value
		case "TMPDIR":
			temporary = &value
		}
	}
	captured, err := sourcetemp.CaptureFromTMPDIR(temporary)
	if err != nil {
		return BlenderToolRoots{}, err
	}
	roots.Temporary = captured.Standard
	return roots, nil
}

func (s *BlenderService) renderCommand(bin, script, out string, confined bool) BlenderCommand {
	if s.options.ToolRoots == nil {
		return BlenderRenderCommand(bin, script, out, confined)
	}
	command := BlenderRenderCommand(bin, script, out, false)
	if confined {
		roots := s.options.ToolRoots
		command.Program, command.Args = sandbox.ForToolCaptured(out, roots.Temporary, roots.Home).Wrap(command.Program, command.Args)
	}
	return command
}

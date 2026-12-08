// otto-pty-holder is the minimal durable terminal subprocess. Its wire and
// lifecycle implementation are shared with the compatible ottod helper entry.
package main

import (
	"fmt"
	"os"

	"otto/internal/pty"
)

func main() { os.Exit(run(os.Args[1:])) }

func run(args []string) int {
	if len(args) == 0 || args[0] != "pty-holder" {
		fmt.Fprintln(os.Stderr, "otto-pty-holder: expected internal pty-holder entry")
		return 2
	}
	return pty.RunHolderFromStdin()
}

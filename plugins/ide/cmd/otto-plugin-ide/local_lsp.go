package main

import (
	"errors"
	"os"

	"github.com/itzikiusa/otto-plugin-ide/internal/locallsp"
)

const localEditorLSPProtocolVersion = 1

func runLocalEditorLSP(args []string) error {
	if len(args) != 4 {
		return errors.New("local editor LSP requires language, project root, module root and resolved executable")
	}
	lease := locallsp.LocalLease{ProjectRoot: args[1], ModuleRoot: args[2], Executable: args[3], Env: os.Environ()}
	launch, err := locallsp.PlanBuiltin(args[0], lease)
	if err != nil {
		return err
	}
	return launchOnStdio(launch)
}

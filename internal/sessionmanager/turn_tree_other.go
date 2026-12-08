//go:build !darwin || !cgo

package sessionmanager

import "context"

func ownedAgentTurnTable(uint32) (func(context.Context) ([]agentProcRow, error), bool) {
	return turnProcessTable, false
}

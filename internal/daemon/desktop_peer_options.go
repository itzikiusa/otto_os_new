package daemon

import "otto/internal/desktopipc"

// DesktopPeerOptions is a trusted host input populated only after validating
// the installed generation descriptor. Web requests cannot select an artifact.
type DesktopPeerOptions struct {
	SocketPath        string
	TrustedExecutable desktopipc.Artifact
}

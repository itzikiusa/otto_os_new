package insights

import "golang.org/x/sys/unix"

const privateGetTermios = unix.TIOCGETA
const privateSetTermios = unix.TIOCSETA

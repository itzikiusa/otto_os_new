package insights

import "golang.org/x/sys/unix"

const privateGetTermios = unix.TCGETS
const privateSetTermios = unix.TCSETS

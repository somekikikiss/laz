//go:build !windows

package update

import (
	"os"
	"syscall"
)

const openFlags = syscall.O_NONBLOCK

func replace(src, dst string) error { return os.Rename(src, dst) }

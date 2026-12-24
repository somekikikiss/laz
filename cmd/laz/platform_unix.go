//go:build darwin || (linux && !android)

package main

import (
	"errors"
	"os"
	"syscall"

	"laz/internal/engine"
	"laz/internal/system"
)

const runnerGID = groupID

// privileged проверяет права и готовит демон к изменению сети.
func privileged(bin string) (engine.System, error) {
	if os.Geteuid() != 0 {
		return nil, errors.New("демону нужны права root (или флаг --dev)")
	}
	if err := syscall.Setegid(groupID); err != nil {
		return nil, err
	}
	return system.New(groupID, bin), nil
}

func umask() { syscall.Umask(0o077) }

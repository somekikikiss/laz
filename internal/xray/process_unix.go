//go:build !windows

package xray

import (
	"os"
	"os/exec"
	"syscall"
)

const binaryName = "xray"

func baseEnv() []string { return []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin"} }

func setProcAttr(cmd *exec.Cmd, gid int) {
	if gid != 0 {
		cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: 0, Gid: uint32(gid)}}
	}
}

// bindLifetime не нужен: launchd и systemd завершают Xray вместе со службой.
func bindLifetime(*os.Process) {}

func terminate(p *os.Process) { _ = p.Signal(syscall.SIGTERM) }

package xray

import (
	"os"
	"os/exec"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const binaryName = "xray.exe"

// Без SystemRoot в Windows не работают сокеты.
func baseEnv() []string { return []string{"SystemRoot=" + os.Getenv("SystemRoot")} }

func setProcAttr(cmd *exec.Cmd, _ int) { cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true} }

// job завершает Xray вместе со службой, даже если она упала.
var job = sync.OnceValue(func() windows.Handle {
	h, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(h, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		_ = windows.CloseHandle(h)
		return 0
	}
	return h
})

func bindLifetime(p *os.Process) {
	if job() == 0 {
		return
	}
	if h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(p.Pid)); err == nil {
		_ = windows.AssignProcessToJobObject(job(), h)
		_ = windows.CloseHandle(h)
	}
}

// terminate: мягкого сигнала для процесса без окна в Windows нет.
func terminate(p *os.Process) { _ = p.Kill() }

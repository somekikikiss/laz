package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"

	"laz/internal/engine"
	"laz/internal/system"
	"laz/internal/update"
)

const (
	defaultSocket = `\\.\pipe\laz`
	serviceName   = "Laz"
	runnerGID     = 0
)

var (
	home       = programFiles()
	defaultBin = filepath.Join(home, "service")
	// Состояние лежит в Program Files: в ProgramData папку заранее мог бы создать любой пользователь.
	defaultDir = filepath.Join(home, "state")
)

func programFiles() string {
	dir, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	if err != nil {
		dir = `C:\Program Files`
	}
	return filepath.Join(dir, "Laz")
}

func umask() {}

func currentUser() string {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return ""
	}
	return u.User.Sid.String()
}

func privileged(bin string) (engine.System, error) {
	if !windows.GetCurrentProcessToken().IsElevated() {
		return nil, errors.New("службе нужны права администратора")
	}
	system.ClearDNS() // правило могло остаться после падения
	return system.New(0, bin), nil
}

type service struct{ args []string }

func (s service) Execute(_ []string, req <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	status <- svc.Status{State: svc.StartPending}
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	type result struct {
		updated bool
		err     error
	}
	done := make(chan result, 1)
	go func() {
		updated, err := daemon(ctx, s.args)
		done <- result{updated, err}
	}()
	status <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	for {
		select {
		case r := <-done:
			if r.updated || r.err != nil {
				return true, 1 // Windows перезапустит службу
			}
			return false, 0
		case c := <-req:
			switch c.Cmd {
			case svc.Interrogate:
				status <- c.CurrentStatus
			case svc.Stop, svc.Shutdown:
				status <- svc.Status{State: svc.StopPending, WaitHint: 15000}
				stop()
			}
		}
	}
}

func runDaemon(args []string) error {
	if ok, err := svc.IsWindowsService(); err != nil {
		return err
	} else if !ok {
		return errors.New("демон запускает Windows, поставьте службу командой laz install")
	}
	return svc.Run(serviceName, service{args})
}

func platformCommand(args []string) (bool, error) {
	switch {
	case args[0] == "install" && len(args) == 2:
		return true, install(args[1])
	case args[0] == "uninstall":
		return true, uninstall()
	case args[0] == "whoami":
		fmt.Println(currentUser())
		return true, nil
	}
	return false, nil
}

// install ставит службу из папки, где лежит эта программа. Управлять ей сможет пользователь sid.
func install(sid string) error {
	if _, err := windows.StringToSid(sid); err != nil {
		return errors.New("неверный SID пользователя")
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	src := filepath.Dir(exe)
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	if err := removeService(m); err != nil {
		return err
	}
	if err := os.MkdirAll(defaultBin, 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(defaultDir, 0o700); err != nil {
		return err
	}
	// В состоянии лежат ключи серверов: читать его могут только система и администраторы.
	sd, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)")
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	if err := windows.SetNamedSecurityInfo(defaultDir, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		return err
	}
	if filepath.Clean(src) != defaultBin {
		for _, name := range update.Files {
			if err := copyFile(filepath.Join(src, name), filepath.Join(defaultBin, name)); err != nil {
				return err
			}
		}
	}
	s, err := m.CreateService(serviceName, filepath.Join(defaultBin, "laz.exe"), mgr.Config{
		DisplayName: "Laz VPN", Description: "Держит VPN-соединение Laz", StartType: mgr.StartAutomatic,
	}, "daemon", "--user", sid)
	if err != nil {
		return err
	}
	defer s.Close()
	again := mgr.RecoveryAction{Type: mgr.ServiceRestart, Delay: time.Second}
	if err := s.SetRecoveryActions([]mgr.RecoveryAction{again, again, again}, 60); err != nil {
		return err
	}
	if err := s.SetRecoveryActionsOnNonCrashFailures(true); err != nil {
		return err
	}
	return s.Start()
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("нет файла %s", filepath.Base(src))
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Close())
}

// removeService останавливает и удаляет прежнюю службу, если она есть.
func removeService(m *mgr.Mgr) error {
	s, err := m.OpenService(serviceName)
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return nil
	}
	if err != nil {
		return err
	}
	_, _ = s.Control(svc.Stop)
	for range 100 {
		if st, err := s.Query(); err != nil || st.State == svc.Stopped {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	err = s.Delete()
	_ = s.Close()
	if err != nil && !errors.Is(err, windows.ERROR_SERVICE_MARKED_FOR_DELETE) {
		return err
	}
	for range 50 {
		s, err := m.OpenService(serviceName)
		if err != nil {
			return nil
		}
		_ = s.Close()
		time.Sleep(200 * time.Millisecond)
	}
	return errors.New("прежняя служба не удалилась, перезагрузите компьютер")
}

// uninstall удаляет службу, правила сети и ключи серверов.
func uninstall() error {
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	if err := removeService(m); err != nil {
		return err
	}
	system.ClearDNS()
	return errors.Join(system.New(0, defaultBin).KillSwitchOff(""), os.RemoveAll(defaultDir))
}

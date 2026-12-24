package ipc

import (
	"context"
	"errors"
	"net"
	"time"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

// access — чтение и запись без права создавать свои копии канала.
const access = 0x12019b

// Listen создаёт канал, доступный только службе и пользователю с этим SID.
func Listen(path string, user string) (net.Listener, error) {
	if _, err := windows.StringToSid(user); err != nil {
		return nil, errors.New("неверный SID пользователя")
	}
	// Сетевой вход запрещён.
	sddl := "O:SYG:SYD:P(D;;GA;;;NU)(A;;GA;;;SY)(A;;0x12019b;;;" + user + ")"
	return winio.ListenPipe(path, &winio.PipeConfig{SecurityDescriptor: sddl})
}

// dial проверяет, что канал создала служба: чужая программа могла занять его имя.
func dial(path string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	c, err := winio.DialPipeAccess(ctx, path, access)
	if err != nil {
		return nil, err
	}
	f, ok := c.(interface{ Fd() uintptr })
	if !ok {
		_ = c.Close()
		return nil, errors.New("не удалось проверить службу")
	}
	sd, err := windows.GetSecurityInfo(windows.Handle(f.Fd()), windows.SE_KERNEL_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err == nil {
		var owner *windows.SID
		if owner, _, err = sd.Owner(); err == nil && !owner.IsWellKnown(windows.WinLocalSystemSid) {
			err = errors.New("канал управления занят чужой программой")
		}
	}
	if err != nil {
		_ = c.Close()
		return nil, err
	}
	return c, nil
}

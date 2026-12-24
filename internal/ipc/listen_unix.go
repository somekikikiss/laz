//go:build !windows

package ipc

import (
	"errors"
	"net"
	"os"
	"strconv"
)

// Listen создаёт сокет, доступный только пользователю user: остальные им не управляют.
func Listen(path string, user string) (net.Listener, error) {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	uid, err := strconv.Atoi(user)
	if err == nil {
		err = os.Chmod(path, 0o600)
	}
	if err == nil && uid != os.Getuid() {
		err = os.Chown(path, uid, -1)
	}
	if err != nil {
		_ = l.Close()
		return nil, err
	}
	return l, nil
}

func dial(path string) (net.Conn, error) { return net.Dial("unix", path) }

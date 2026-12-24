package update

import (
	"errors"
	"os"
)

const openFlags = 0

// replace: работающую программу в Windows нельзя перезаписать, но можно переименовать.
func replace(src, dst string) error {
	old := dst + ".old"
	if err := os.Remove(old); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Rename(dst, old); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Rename(src, dst); err != nil {
		_ = os.Rename(old, dst)
		return err
	}
	_ = os.Remove(old) // работающий файл удалится при следующем обновлении
	return nil
}

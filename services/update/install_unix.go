//go:build darwin || linux

package update

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

func helperExecutable(dir string) (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	helper := filepath.Join(dir, helperName)
	return helper, copyExecutable(exe, helper)
}

func waitForExit(pid int) error {
	deadline := time.Now().Add(time.Minute)
	for time.Now().Before(deadline) {
		err := syscall.Kill(pid, 0)
		if errors.Is(err, syscall.ESRCH) {
			return nil
		}
		if err != nil {
			return err
		}
		time.Sleep(100 * time.Millisecond)
	}
	return errors.New("等待 H-Reader 退出超时")
}

func cleanHelper(dir string) {
	_ = os.Remove(filepath.Join(dir, helperName))
	_ = os.Remove(dir)
}

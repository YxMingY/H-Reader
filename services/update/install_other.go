//go:build !windows && !darwin && !linux

package update

import (
	"errors"
	"os"
)

func currentTarget() target { return target{} }

func helperExecutable(string) (string, error) { return os.Executable() }

func waitForExit(int) error { return errors.ErrUnsupported }

func cleanHelper(string) {}

func installPackage(target, string) error { return errors.ErrUnsupported }

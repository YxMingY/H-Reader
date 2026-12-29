package update

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/windows"
)

func TestRepeatedSTAInitialization(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	initSTA := func() error {
		return windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED)
	}
	if err := initSTA(); err != nil && err != syscall.Errno(1) {
		t.Fatal(err)
	}
	defer windows.CoUninitialize()

	var second error
	ran := false
	err := withCOM(func() error {
		second = initSTA()
		return second
	}, windows.CoUninitialize, func() { ran = true })
	if second != syscall.Errno(1) || err != nil || !ran {
		t.Fatalf("second initialization=%v, err=%v, ran=%t", second, err, ran)
	}
}

func TestUpdateFailureLog(t *testing.T) {
	root := t.TempDir()
	t.Setenv("LOCALAPPDATA", root)
	logSystemFailure("CoInitializeEx", syscall.Errno(0x80010106))
	logSystemFailure("ShellExecuteExW", fmt.Errorf("private path: %w", windows.ERROR_ACCESS_DENIED))
	logUpdateFailure("nsis.exit", 65)
	data, err := os.ReadFile(filepath.Join(root, "hreader", "update.log"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"stage=CoInitializeEx code=2147549446 (0x80010106)", "stage=ShellExecuteExW code=5", "stage=nsis.exit code=65"} {
		if !strings.Contains(string(data), want) {
			t.Errorf("missing %q in %s", want, data)
		}
	}
	if strings.Contains(string(data), "private path") {
		t.Fatal("logged error text")
	}
}

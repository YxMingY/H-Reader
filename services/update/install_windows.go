package update

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func currentTarget() target {
	if runtime.GOARCH != "amd64" {
		return target{}
	}
	exe, err := os.Executable()
	if err != nil {
		return target{}
	}
	kind := "windows-portable"
	if _, err := os.Stat(filepath.Join(filepath.Dir(exe), "uninstall.exe")); err == nil &&
		strings.EqualFold(filepath.Base(exe), "hreader.exe") {
		kind = "windows-setup"
	}
	return target{kind: kind, path: exe}
}

func helperExecutable(dir string) (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	helper := filepath.Join(dir, helperName)
	return helper, copyExecutable(exe, helper)
}

func waitForExit(pid int) error {
	process, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
		return nil
	}
	if err != nil {
		return err
	}
	defer windows.CloseHandle(process)
	return waitForProcess(process, 60_000)
}

func waitForProcess(process windows.Handle, timeout uint32) error {
	result, err := windows.WaitForSingleObject(process, timeout)
	if err != nil {
		return err
	}
	if result != windows.WAIT_OBJECT_0 {
		return errors.New("等待进程退出超时")
	}
	return nil
}

func cleanHelper(dir string) {
	go func() {
		for attempt := 0; attempt < 20; attempt++ {
			err := os.Remove(filepath.Join(dir, helperName))
			if err == nil || errors.Is(err, os.ErrNotExist) {
				_ = os.Remove(dir)
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
	}()
}

func installPackage(t target, artifact string) error {
	switch t.kind {
	case "windows-portable":
		return replaceExecutable(artifact, t.path)
	case "windows-setup":
		return runSetup(artifact, filepath.Dir(t.path))
	default:
		return errors.New("此安装方式不支持自动更新")
	}
}

func runSetup(artifact, destination string) error {
	type shellExecuteInfo struct {
		size, mask uint32
		window     windows.Handle
		verb       *uint16
		file       *uint16
		parameters *uint16
		directory  *uint16
		show       int32
		instance   windows.Handle
		idList     uintptr
		class      *uint16
		classKey   windows.Handle
		hotKey     uint32
		icon       windows.Handle
		process    windows.Handle
	}
	// NSIS requires /D to be last and unquoted, even for paths with spaces.
	info := shellExecuteInfo{
		mask:       0x00000040 | 0x00000100, // SEE_MASK_NOCLOSEPROCESS | SEE_MASK_NOASYNC
		verb:       windows.StringToUTF16Ptr("runas"),
		file:       windows.StringToUTF16Ptr(artifact),
		parameters: windows.StringToUTF16Ptr("/S /D=" + destination),
		show:       windows.SW_SHOWNORMAL,
	}
	info.size = uint32(unsafe.Sizeof(info))
	shellExecute := windows.NewLazySystemDLL("shell32.dll").NewProc("ShellExecuteExW")
	ok, _, err := shellExecute.Call(uintptr(unsafe.Pointer(&info)))
	runtime.KeepAlive(&info)
	if ok == 0 {
		if errors.Is(err, windows.ERROR_CANCELLED) {
			return errors.New("已取消 Windows 安装授权")
		}
		return fmt.Errorf("无法运行 Windows 安装程序：%w", err)
	}
	if info.process == 0 {
		return errors.New("无法获取 Windows 安装结果")
	}
	defer windows.CloseHandle(info.process)
	if err := waitForProcess(info.process, windows.INFINITE); err != nil {
		return err
	}
	var code uint32
	if err := windows.GetExitCodeProcess(info.process, &code); err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("Windows 安装程序退出，代码 %d", code)
	}
	return nil
}

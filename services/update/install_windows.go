package update

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const uninstallKey = `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\xMing KaedeHReader`
const helperArg = "--hreader-update-helper"

func registration() (string, string) {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, uninstallKey, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if err != nil {
		return "", ""
	}
	defer k.Close()
	dir, _, _ := k.GetStringValue("InstallLocation")
	version, _, _ := k.GetStringValue("DisplayVersion")
	if !filepath.IsAbs(dir) || len(filepath.VolumeName(dir)) != 2 || len(filepath.Clean(dir)) <= 3 {
		return "", ""
	}
	return filepath.Join(dir, "hreader.exe"), version
}

func installed() bool {
	exe, err := os.Executable()
	path, _ := registration()
	return err == nil && strings.EqualFold(exe, path)
}

var helperError = errors.New("无法准备更新，请重新下载或手动安装。")

// The helper must hold a handle to this exact process and a verified,
// write-locked installer before the UI is allowed to quit.
func launchHelper(dir string, t ticket, beforeQuit func() error) error {
	exe, _ := registration()
	path := filepath.Join(dir, "restart.exe")
	src, err := os.Open(exe)
	if err != nil {
		return helperError
	}
	defer src.Close()
	dst, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
	if err != nil {
		return helperError
	}
	_, err = io.Copy(dst, src)
	closeErr := dst.Close()
	if err != nil || closeErr != nil {
		os.Remove(path)
		return helperError
	}
	cmd := exec.Command(path, helperArg, strconv.Itoa(os.Getpid()))
	cmd.Dir = dir
	in, err := cmd.StdinPipe()
	if err != nil {
		return helperError
	}
	defer in.Close()
	out, err := cmd.StdoutPipe()
	if err != nil {
		return helperError
	}
	defer out.Close()
	if cmd.Start() != nil {
		os.Remove(path)
		return helperError
	}
	handedOff := false
	defer func() {
		if !handedOff {
			in.Close()
			cmd.Process.Kill()
			cmd.Wait()
			os.Remove(path)
		}
	}()
	ready := make(chan bool, 1)
	go func() {
		if json.NewEncoder(in).Encode(t) != nil {
			ready <- false
			return
		}
		var b [1]byte
		_, err := io.ReadFull(out, b[:])
		ready <- err == nil && b[0] == 1
	}()
	select {
	case ok := <-ready:
		if !ok {
			return helperError
		}
	case <-time.After(45 * time.Second):
		return helperError
	}
	if err := beforeQuit(); err != nil {
		return err
	}
	if _, err = in.Write([]byte{1}); err != nil {
		return helperError
	}
	handedOff = true
	go cmd.Wait()
	return nil
}

// Windows cannot remove the running helper. The restarted reader only
// removes the fixed helper name in its own generated temporary directory.
func cleanupHelper() {
	const env = "HREADER_FINISHED_UPDATE"
	name := os.Getenv(env)
	os.Unsetenv(env)
	suffix, ok := strings.CutPrefix(name, "hreader-update-")
	if !ok || !installed() {
		return
	}
	if _, err := strconv.ParseUint(suffix, 10, 32); err != nil {
		return
	}
	dir := filepath.Join(os.TempDir(), name)
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return
	}
	go func() {
		for range 20 {
			if err := os.Remove(filepath.Join(dir, "restart.exe")); err == nil || os.IsNotExist(err) {
				os.Remove(dir)
				return
			}
			time.Sleep(250 * time.Millisecond)
		}
	}()
}

func RunHelper() (bool, error) {
	if len(os.Args) != 3 || os.Args[1] != helperArg {
		cleanupHelper()
		return false, nil
	}
	return true, runHelper()
}

func runHelper() error {
	pid, err := strconv.ParseUint(os.Args[2], 10, 32)
	if err != nil || pid != uint64(os.Getppid()) {
		return helperError
	}
	parent, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		logSystemFailure("parent.open", err)
		return helperError
	}
	defer windows.CloseHandle(parent)
	buf := make([]uint16, 32768)
	n := uint32(len(buf))
	exe, _ := registration()
	if err := windows.QueryFullProcessImageName(parent, 0, &buf[0], &n); err != nil {
		logSystemFailure("parent.image", err)
		return notInstalled
	}
	if !strings.EqualFold(windows.UTF16ToString(buf), exe) {
		logUpdateFailure("parent.path_mismatch", 0)
		return notInstalled
	}
	var t ticket
	if json.NewDecoder(io.LimitReader(os.Stdin, 512<<10)).Decode(&t) != nil {
		return invalid
	}
	a, err := t.artifact()
	if err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	dir := filepath.Dir(self)
	if !strings.EqualFold(filepath.Base(self), "restart.exe") || !strings.HasPrefix(filepath.Base(dir), "hreader-update-") {
		return helperError
	}
	setup := filepath.Join(dir, "Setup.exe")
	h, err := windows.CreateFile(windows.StringToUTF16Ptr(setup), windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		logSystemFailure("setup.open", err)
		return helperError
	}
	f := os.NewFile(uintptr(h), setup)
	defer f.Close()
	if a.Verify(f) != nil {
		logUpdateFailure("setup.verify", 0)
		return corrupt
	}
	if _, err = os.Stdout.Write([]byte{1}); err != nil {
		return helperError
	}
	var proceed [1]byte
	if _, err = io.ReadFull(os.Stdin, proceed[:]); err != nil || proceed[0] != 1 {
		return helperError
	}
	wait, err := windows.WaitForSingleObject(parent, 60000)
	if err != nil || wait != windows.WAIT_OBJECT_0 {
		if err != nil {
			logSystemFailure("parent.wait", err)
		} else {
			logUpdateFailure("parent.wait_status", wait)
		}
		warn("原程序未退出，已取消安装。")
		return helperError
	}
	expected := strings.TrimSuffix(strings.TrimPrefix(a.Name, "H-Reader-v"), "-Windows-x64-Setup.exe")
	current, _ := registration()
	if !strings.EqualFold(exe, current) {
		logUpdateFailure("install.path_before", 0)
		return notInstalled
	}
	err = elevate(setup)
	f.Close()
	os.Remove(setup)
	current, version := registration()
	if !strings.EqualFold(current, exe) {
		logUpdateFailure("install.path_after", 0)
		warn("安装位置已变化，请手动启动 H-Reader。")
		return notInstalled
	}
	if err == nil && version != expected {
		logUpdateFailure("install.version_mismatch", 0)
	}
	if err != nil || version != expected {
		if errors.Is(err, windows.ERROR_CANCELLED) {
			warn("已取消管理员授权，将重新打开 H-Reader。")
		} else {
			warn("更新未完成，将尝试重新打开 H-Reader。若无法启动，请手动重新安装。")
		}
	}
	restart := exec.Command(exe)
	restart.Dir = filepath.Dir(exe)
	restart.Env = append(os.Environ(), "HREADER_FINISHED_UPDATE="+filepath.Base(dir))
	if err = restart.Start(); err != nil {
		logSystemFailure("restart.start", err)
		warn("无法启动 H-Reader，请手动重新安装。")
		return err
	}
	return restart.Process.Release()
}

func warn(text string) {
	windows.MessageBox(0, windows.StringToUTF16Ptr(text), windows.StringToUTF16Ptr("H-Reader"), windows.MB_ICONWARNING|windows.MB_OK)
}

// SHELLEXECUTEINFOW, including the trailing process handle requested by
// SEE_MASK_NOCLOSEPROCESS. Only Setup runs elevated, never the reader.
type shellExecuteInfo struct {
	size, mask              uint32
	hwnd                    windows.HWND
	verb, file, params, dir *uint16
	show                    int32
	instance                windows.Handle
	idList, class, classKey uintptr
	hotKey                  uint32
	icon                    uintptr
	process                 windows.Handle
}

func elevate(path string) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	var launchErr error
	err := withCOM(func() error {
		return windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED)
	}, windows.CoUninitialize, func() {
		launchErr = runElevatedSetup(path)
	})
	if err != nil {
		return logSystemFailure("CoInitializeEx", err)
	}
	return launchErr
}

func runElevatedSetup(path string) error {
	info := shellExecuteInfo{
		mask: 0x40 | 0x100 | 0x400, // NOCLOSEPROCESS | NOASYNC | FLAG_NO_UI
		verb: windows.StringToUTF16Ptr("runas"), file: windows.StringToUTF16Ptr(path),
		params: windows.StringToUTF16Ptr("/S /HREADERUPDATE"), dir: windows.StringToUTF16Ptr(filepath.Dir(path)), show: windows.SW_SHOWNORMAL,
	}
	info.size = uint32(unsafe.Sizeof(info))
	proc := windows.NewLazySystemDLL("shell32.dll").NewProc("ShellExecuteExW")
	ok, _, err := proc.Call(uintptr(unsafe.Pointer(&info)))
	if ok == 0 {
		return logSystemFailure("ShellExecuteExW", err)
	}
	if info.process == 0 {
		logUpdateFailure("ShellExecuteExW.no_process", 0)
		return helperError
	}
	defer windows.CloseHandle(info.process)
	status, err := windows.WaitForSingleObject(info.process, windows.INFINITE)
	if err != nil {
		logSystemFailure("setup.wait", err)
		return helperError
	}
	if status != windows.WAIT_OBJECT_0 {
		logUpdateFailure("setup.wait_status", status)
		return helperError
	}
	var code uint32
	if err := windows.GetExitCodeProcess(info.process, &code); err != nil {
		logSystemFailure("GetExitCodeProcess", err)
		return helperError
	}
	if code != 0 {
		logUpdateFailure("nsis.exit", code)
		return helperError
	}
	return nil
}

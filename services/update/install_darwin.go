package update

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

func currentTarget() target {
	exe, err := os.Executable()
	if err != nil {
		return target{}
	}
	if _, err := appBundle(exe); err != nil {
		return target{}
	}
	return target{kind: "mac-" + runtime.GOARCH, path: exe}
}

func appBundle(exe string) (string, error) {
	macos := filepath.Dir(exe)
	contents := filepath.Dir(macos)
	bundle := filepath.Dir(contents)
	if filepath.Base(macos) != "MacOS" || filepath.Base(contents) != "Contents" ||
		!strings.HasSuffix(filepath.Base(bundle), ".app") {
		return "", errors.New("当前程序未在 macOS 应用包内运行")
	}
	return bundle, nil
}

func installPackage(t target, artifact string) error {
	bundle, err := appBundle(t.path)
	if err != nil {
		return err
	}
	mount, err := os.MkdirTemp(filepath.Dir(artifact), "volume-")
	if err != nil {
		return err
	}
	defer os.Remove(mount)
	if err := exec.Command("/usr/bin/hdiutil", "attach", "-readonly", "-nobrowse", "-mountpoint", mount, artifact).Run(); err != nil {
		return fmt.Errorf("无法挂载更新磁盘映像：%w", err)
	}
	defer exec.Command("/usr/bin/hdiutil", "detach", mount).Run()

	dir, err := os.MkdirTemp(filepath.Dir(bundle), ".hreader-update-")
	if err != nil {
		return fmt.Errorf("无法写入应用所在目录：%w", err)
	}
	staged := filepath.Join(dir, "H-Reader.app")
	backup := filepath.Join(dir, "previous.app")
	keepBackup := false
	defer func() {
		if !keepBackup {
			_ = os.RemoveAll(dir)
		}
	}()
	if err := exec.Command("/usr/bin/ditto", filepath.Join(mount, "H-Reader.app"), staged).Run(); err != nil {
		return fmt.Errorf("无法复制更新应用：%w", err)
	}
	plist := filepath.Join(staged, "Contents", "Info.plist")
	identifier, err := exec.Command("/usr/libexec/PlistBuddy", "-c", "Print :CFBundleIdentifier", plist).Output()
	if err != nil || strings.TrimSpace(string(identifier)) != "site.kaede.hreader" {
		return errors.New("更新应用的标识不匹配")
	}
	if err := exec.Command("/usr/bin/codesign", "--verify", "--deep", "--strict", staged).Run(); err != nil {
		return fmt.Errorf("更新应用签名校验失败：%w", err)
	}
	relative, err := filepath.Rel(bundle, t.path)
	if err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(staged, relative)); err != nil {
		return errors.New("更新应用缺少可执行文件")
	}
	if err := os.Rename(bundle, backup); err != nil {
		return fmt.Errorf("无法移出旧版应用：%w", err)
	}
	if err := os.Rename(staged, bundle); err != nil {
		restoreErr := os.Rename(backup, bundle)
		if restoreErr != nil {
			keepBackup = true
			return fmt.Errorf("替换失败，旧版保存在 %s：%w", backup, errors.Join(err, restoreErr))
		}
		return fmt.Errorf("替换应用失败：%w", err)
	}
	return nil
}

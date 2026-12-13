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
	if runtime.GOARCH != "amd64" {
		return target{}
	}
	if path := os.Getenv("APPIMAGE"); filepath.IsAbs(path) {
		path, err := filepath.EvalSymlinks(path)
		if err == nil {
			return target{kind: "linux-appimage", path: path}
		}
	}
	exe, err := os.Executable()
	if err == nil && exe == "/usr/local/bin/hreader" {
		owner, err := exec.Command("/usr/bin/dpkg-query", "-S", exe).Output()
		if err == nil && strings.HasPrefix(string(owner), "hreader: ") {
			if _, err := os.Stat("/usr/bin/pkexec"); err == nil || os.Geteuid() == 0 {
				return target{kind: "linux-deb", path: exe}
			}
		}
	}
	return target{}
}

func installPackage(t target, artifact string) error {
	switch t.kind {
	case "linux-appimage":
		return replaceExecutable(artifact, t.path)
	case "linux-deb":
		cmd := exec.Command("/usr/bin/pkexec", "/usr/bin/dpkg", "-i", artifact)
		if os.Geteuid() == 0 {
			cmd = exec.Command("/usr/bin/dpkg", "-i", artifact)
		}
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("Debian 安装程序执行失败：%w", err)
		}
		return nil
	default:
		return errors.New("此安装方式不支持自动更新")
	}
}

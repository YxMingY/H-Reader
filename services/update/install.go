package update

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	stagePrefix = "hreader-update-"
	helperFlag  = "--hreader-install-update"
	helperName  = "updater.exe"
	errorEnv    = "HREADER_UPDATE_ERROR"
	cleanupEnv  = "HREADER_UPDATE_CLEANUP"
)

type target struct {
	kind string
	path string
}

func (t target) selectAsset(release release, hasManifest bool) asset {
	var suffixes []string
	switch t.kind {
	case "windows-setup":
		suffixes = []string{"-Windows-x64-Setup.exe"}
	case "windows-portable":
		suffixes = []string{"-Windows-x64.exe"}
	case "mac-arm64":
		suffixes = []string{"-macOS-arm64.dmg", "-macOS-universal.dmg"}
	case "mac-amd64":
		suffixes = []string{"-macOS-x86_64.dmg", "-macOS-universal.dmg"}
	case "linux-appimage":
		suffixes = []string{"-Linux-x86_64.AppImage"}
	case "linux-deb":
		suffixes = []string{"-Linux-amd64.deb"}
	}
	for _, suffix := range suffixes {
		for _, candidate := range release.Assets {
			if candidate.Name != "H-Reader-"+release.Tag+suffix ||
				candidate.Size < 0 || candidate.Size > maxPackage {
				continue
			}
			if _, valid := digestValue(candidate.Digest); valid || hasManifest {
				return candidate
			}
		}
	}
	return asset{}
}

func startInstaller(dir, artifact, digest string, t target) error {
	command, err := helperExecutable(dir)
	if err != nil {
		return err
	}
	cmd := exec.Command(command, helperFlag, strconv.Itoa(os.Getpid()), t.kind, t.path, artifact, digest)
	cmd.Env = updateEnvironment()
	if err := cmd.Start(); err != nil {
		return err
	}
	_ = cmd.Process.Release()
	return nil
}

// RunInstaller handles the updater subprocess before the desktop window is created.
func RunInstaller(args []string) (bool, error) {
	if len(args) == 0 || args[0] != helperFlag {
		return false, nil
	}
	if len(args) != 6 {
		return true, errors.New("无效的更新任务")
	}
	parent, err := strconv.Atoi(args[1])
	t := target{kind: args[2], path: args[3]}
	artifact, digest := args[4], args[5]
	dir := filepath.Dir(artifact)
	temp, tempErr := filepath.Abs(os.TempDir())
	if err != nil || parent <= 1 || tempErr != nil || !filepath.IsAbs(t.path) ||
		!strings.EqualFold(filepath.Dir(dir), temp) || !strings.HasPrefix(filepath.Base(dir), stagePrefix) {
		return true, errors.New("无效的更新任务")
	}
	if err := waitForExit(parent); err != nil {
		_ = os.Remove(artifact)
		return true, err
	}

	installErr := verifyPackage(artifact, digest)
	if installErr == nil {
		installErr = installPackage(t, artifact)
	}
	_ = os.Remove(artifact)
	cmd := exec.Command(t.path)
	cmd.Env = updateEnvironment()
	if installErr != nil {
		cmd.Env = append(cmd.Env, errorEnv+"="+installErr.Error())
	}
	if _, err := os.Stat(filepath.Join(dir, helperName)); err == nil {
		cmd.Env = append(cmd.Env, cleanupEnv+"="+dir)
	} else {
		_ = os.Remove(dir)
	}
	if err := cmd.Start(); err != nil {
		return true, errors.Join(installErr, err)
	}
	_ = cmd.Process.Release()
	return true, nil
}

func PreviousInstallError() string {
	if dir := os.Getenv(cleanupEnv); dir != "" {
		temp, err := filepath.Abs(os.TempDir())
		if err == nil && strings.EqualFold(filepath.Dir(dir), temp) &&
			strings.HasPrefix(filepath.Base(dir), stagePrefix) {
			cleanHelper(dir)
		}
	}
	message := os.Getenv(errorEnv)
	_ = os.Unsetenv(errorEnv)
	_ = os.Unsetenv(cleanupEnv)
	return message
}

func updateEnvironment() []string {
	var env []string
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		switch key {
		case errorEnv, cleanupEnv, "APPIMAGE", "APPDIR", "OWD":
		default:
			env = append(env, entry)
		}
	}
	return env
}

func verifyPackage(path, digest string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return err
	}
	if "sha256:"+hex.EncodeToString(hash.Sum(nil)) != digest {
		return errors.New("安装包校验失败")
	}
	return nil
}

func copyExecutable(source, destination string) error {
	from, err := os.Open(source)
	if err != nil {
		return err
	}
	defer from.Close()
	to, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0755)
	if err != nil {
		return err
	}
	_, err = io.Copy(to, from)
	return errors.Join(err, to.Close())
}

func replaceExecutable(artifact, destination string) error {
	dir, err := os.MkdirTemp(filepath.Dir(destination), ".hreader-update-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	staged := filepath.Join(dir, filepath.Base(destination))
	if err := copyExecutable(artifact, staged); err != nil {
		return err
	}
	if err := os.Rename(staged, destination); err != nil {
		return fmt.Errorf("替换 H-Reader 失败：%w", err)
	}
	return nil
}

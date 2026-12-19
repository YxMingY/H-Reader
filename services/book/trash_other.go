//go:build !darwin || ios || !cgo

package book

import (
	"errors"
	"os"
	"os/exec"
	"runtime"
)

func trashPDF(path string) error {
	if runtime.GOOS == "windows" {
		cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", `$ErrorActionPreference='Stop'
 Add-Type -AssemblyName Microsoft.VisualBasic
 if ([System.IO.Directory]::Exists($env:HREADER_TRASH_PATH)) {
    if ([System.IO.Directory]::GetFileSystemEntries($env:HREADER_TRASH_PATH).Length) { throw 'Directory is not empty' }
    [Microsoft.VisualBasic.FileIO.FileSystem]::DeleteDirectory($env:HREADER_TRASH_PATH,'OnlyErrorDialogs','SendToRecycleBin','ThrowException')
 } else {
    [Microsoft.VisualBasic.FileIO.FileSystem]::DeleteFile($env:HREADER_TRASH_PATH,'OnlyErrorDialogs','SendToRecycleBin','ThrowException')
 }`)
		cmd.Env = append(os.Environ(), "HREADER_TRASH_PATH="+path)
		return cmd.Run()
	}
	if runtime.GOOS == "linux" {
		return exec.Command("gio", "trash", "--", path).Run()
	}
	return errors.New("系统回收站不可用")
}

package update

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// WebView2 initializes the helper's main thread before main runs. The
// Windows wrapper reports S_FALSE as Errno(1), but COM counts it as success.
func withCOM(initialize func() error, uninitialize func(), run func()) error {
	const sFalse = syscall.Errno(1)
	if err := initialize(); err != nil && err != sFalse {
		return err
	}
	defer uninitialize()
	run()
	return nil
}

// Only write fixed stage names and numeric codes. Errors can contain paths,
// command lines or other user data. Logging is best effort.
func logSystemFailure(stage string, err error) error {
	var code syscall.Errno
	errors.As(err, &code)
	logUpdateFailure(stage, uint32(code))
	return err
}

func logUpdateFailure(stage string, code uint32) {
	cache, err := os.UserCacheDir()
	if err != nil || !filepath.IsAbs(cache) {
		return
	}
	dir := filepath.Join(cache, "hreader")
	if os.MkdirAll(dir, 0700) != nil {
		return
	}
	f, err := os.OpenFile(filepath.Join(dir, "update.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s stage=%s code=%d (0x%08X)\n", time.Now().UTC().Format(time.RFC3339), stage, code, code)
}

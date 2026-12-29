//go:build darwin && arm64 && cgo && sparkle

package update

/*
#cgo CFLAGS: -F${SRCDIR}/../../build/darwin/sparkle-sdk
#cgo LDFLAGS: -F${SRCDIR}/../../build/darwin/sparkle-sdk -framework Sparkle -framework Cocoa
#include <stdlib.h>
int hrCapability(void);
int hrStart(const char *,const char *,const char *,long long,int);
int hrState(void);
int hrResume(void);
*/
import "C"
import (
	"errors"
	"strconv"
	"strings"
	"unsafe"
)

func macCapability() (bool, string) {
	switch C.hrCapability() {
	case 1:
		return true, ""
	case 2:
		return false, "请先将 H-Reader 拖入「应用程序」，从那里打开后再更新。"
	default:
		return false, ""
	}
}

func startMac(r Result) error {
	ok, hint := macCapability()
	if !ok {
		if hint != "" {
			return errors.New(hint)
		}
		return notInstalled
	}
	file := "appcast.xml"
	if r.Source == "gitee" {
		file = "appcast-gitee.xml"
	}
	feed := C.CString(r.Download[:strings.LastIndex(r.Download, "/")+1] + file)
	archive := C.CString(r.Download)
	build := C.CString(strconv.Itoa(r.Build))
	defer C.free(unsafe.Pointer(feed))
	defer C.free(unsafe.Pointer(archive))
	defer C.free(unsafe.Pointer(build))
	beta := 0
	if strings.Contains(r.Version, "-") {
		beta = 1
	}
	switch C.hrStart(feed, archive, build, C.longlong(r.Size), C.int(beta)) {
	case 1:
		return nil
	case 2:
		return busy
	default:
		return errors.New("无法启动 macOS 更新，请使用手动下载。")
	}
}
func macState() string {
	switch C.hrState() {
	case 1:
		return "active"
	case 2:
		return "ready"
	case 3:
		return "failed"
	default:
		return "idle"
	}
}
func resumeMac() error {
	if C.hrResume() == 0 {
		return errors.New("安装请求已失效，请重新检查更新。")
	}
	return nil
}

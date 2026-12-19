//go:build darwin && cgo && !ios

package book

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework AppKit
#import <AppKit/AppKit.h>
int hrStartDrag(const char *json);
*/
import "C"
import (
	"encoding/json"
	"errors"
	"github.com/wailsapp/wails/v3/pkg/application"
	"unsafe"
)

func nativeDrag(paths []string) error {
	b, err := json.Marshal(paths)
	if err != nil {
		return err
	}
	p := C.CString(string(b))
	defer C.free(unsafe.Pointer(p))
	return application.InvokeSyncWithError(func() error {
		if C.hrStartDrag(p) == 0 {
			return errors.New("无法开始文件拖动")
		}
		return nil
	})
}

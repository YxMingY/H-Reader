//go:build darwin && cgo && !ios

package book

/*
#cgo LDFLAGS: -framework PDFKit -framework CoreGraphics -framework ImageIO
#include <stdlib.h>
int hrRenderCover(const char *path, void **result);
*/
import "C"

import (
	"errors"
	"strings"
	"unsafe"
)

func renderNativeCover(path string) ([]byte, error) {
	if path == "" || strings.IndexByte(path, 0) >= 0 {
		return nil, errors.New("无效的 PDF 路径")
	}
	name := C.CString(path)
	defer C.free(unsafe.Pointer(name))
	var result unsafe.Pointer
	size := C.hrRenderCover(name, &result)
	if size <= 0 {
		return nil, errors.New("PDFKit 无法生成首页缩略图")
	}
	defer C.free(result)
	return C.GoBytes(result, size), nil
}

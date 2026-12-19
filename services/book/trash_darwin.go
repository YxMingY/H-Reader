//go:build darwin && !ios && cgo

package book

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework Foundation
#import <Foundation/Foundation.h>
static int trashPDFFile(const char *path) {
 @autoreleasepool {
 NSURL *url = [NSURL fileURLWithPath:[NSString stringWithUTF8String:path]];
 return [[NSFileManager defaultManager] trashItemAtURL:url resultingItemURL:nil error:nil];
 }
}
*/
import "C"
import (
	"errors"
	"unsafe"
)

func trashPDF(path string) error {
	p := C.CString(path)
	defer C.free(unsafe.Pointer(p))
	if C.trashPDFFile(p) == 0 {
		return errors.New("无法移到废纸篓")
	}
	return nil
}

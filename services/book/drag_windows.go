package book

import (
	"fmt"
	"github.com/wailsapp/wails/v3/pkg/application"
	"golang.org/x/sys/windows"
	"runtime"
	"syscall"
	"unsafe"
)

// Use Shell's own IDataObject and default drop source. Explorer and chat
// clients can request CF_HDROP without an intermediate file or clipboard.
func nativeDrag(paths []string) error {
	return application.InvokeSyncWithError(func() error {
		shell := windows.NewLazySystemDLL("shell32.dll")
		ole := windows.NewLazySystemDLL("ole32.dll")
		user := windows.NewLazySystemDLL("user32.dll")
		down, _, _ := user.NewProc("GetAsyncKeyState").Call(1)
		if down&0x8000 == 0 {
			return nil
		}
		hr, _, _ := ole.NewProc("OleInitialize").Call(0)
		if int32(hr) < 0 {
			return fmt.Errorf("OLE 初始化失败 %x", hr)
		}
		defer ole.NewProc("OleUninitialize").Call()
		ids := make([]uintptr, len(paths))
		for i, path := range paths {
			name, err := windows.UTF16PtrFromString(path)
			if err != nil {
				return err
			}
			hr, _, _ = shell.NewProc("SHParseDisplayName").Call(uintptr(unsafe.Pointer(name)), 0, uintptr(unsafe.Pointer(&ids[i])), 0, 0)
			if int32(hr) < 0 {
				return fmt.Errorf("无法读取拖动文件 %x", hr)
			}
			defer ole.NewProc("CoTaskMemFree").Call(ids[i])
		}
		var array, object *shellObject
		hr, _, _ = shell.NewProc("SHCreateShellItemArrayFromIDLists").Call(uintptr(len(ids)), uintptr(unsafe.Pointer(&ids[0])), uintptr(unsafe.Pointer(&array)))
		if int32(hr) < 0 {
			return fmt.Errorf("无法创建文件列表 %x", hr)
		}
		defer array.release()
		handler := windows.GUID{Data1: 0xb8c0bd9f, Data2: 0xed24, Data3: 0x455c, Data4: [8]byte{0x83, 0xe6, 0xd5, 0x39, 0x0c, 0x4f, 0xe8, 0xc4}}
		iid := windows.GUID{Data1: 0x10e, Data4: [8]byte{0xc0, 0, 0, 0, 0, 0, 0, 0x46}}
		hr, _, _ = syscall.SyscallN(array.table[3], uintptr(unsafe.Pointer(array)), 0, uintptr(unsafe.Pointer(&handler)), uintptr(unsafe.Pointer(&iid)), uintptr(unsafe.Pointer(&object)))
		if int32(hr) < 0 {
			return fmt.Errorf("无法准备文件拖动 %x", hr)
		}
		defer object.release()
		var effect uint32
		hwnd, _, _ := user.NewProc("GetActiveWindow").Call()
		hr, _, _ = shell.NewProc("SHDoDragDrop").Call(hwnd, uintptr(unsafe.Pointer(object)), 0, 1, uintptr(unsafe.Pointer(&effect)))
		runtime.KeepAlive(ids)
		if int32(hr) < 0 {
			return fmt.Errorf("文件拖动失败 %x", hr)
		}
		return nil
	})
}

type shellObject struct{ table *[4]uintptr }

func (o *shellObject) release() { syscall.SyscallN(o.table[2], uintptr(unsafe.Pointer(o))) }

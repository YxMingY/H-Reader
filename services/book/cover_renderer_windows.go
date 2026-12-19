package book

import (
	"bytes"
	"errors"
	"fmt"
	"image/jpeg"
	"image/png"
	"math"
	"runtime"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// WinRT ABI from windows.data.pdf.h, windows.storage.streams.h and asyncinfo.h.
// Keep these bindings local so Windows builds do not require cgo or a C++ SDK.
var (
	coverCOM          = windows.NewLazySystemDLL("combase.dll")
	coverShell        = windows.NewLazySystemDLL("shcore.dll")
	coverInitialize   = coverCOM.NewProc("RoInitialize")
	coverUninitialize = coverCOM.NewProc("RoUninitialize")
	coverCreateString = coverCOM.NewProc("WindowsCreateString")
	coverDeleteString = coverCOM.NewProc("WindowsDeleteString")
	coverFactory      = coverCOM.NewProc("RoGetActivationFactory")
	coverActivate     = coverCOM.NewProc("RoActivateInstance")
	coverOpenFile     = coverShell.NewProc("CreateRandomAccessStreamOnFile")
	coverAsStream     = coverShell.NewProc("CreateStreamOverRandomAccessStream")

	pdfStaticsID        = windows.GUID{Data1: 0x433a0b5f, Data2: 0xc007, Data3: 0x4788, Data4: [8]byte{0x90, 0xf2, 0x08, 0x14, 0x3d, 0x92, 0x25, 0x99}}
	pdfOptionsID        = windows.GUID{Data1: 0x3c98056f, Data2: 0xb7cf, Data3: 0x4c29, Data4: [8]byte{0x9a, 0x04, 0x52, 0xd9, 0x02, 0x67, 0xf4, 0x25}}
	coverRandomStreamID = windows.GUID{Data1: 0x905a0fe1, Data2: 0xbc53, Data3: 0x11df, Data4: [8]byte{0x8c, 0x49, 0, 0x1e, 0x4f, 0xc6, 0x86, 0xda}}
	coverStreamID       = windows.GUID{Data1: 0xc, Data4: [8]byte{0xc0, 0, 0, 0, 0, 0, 0, 0x46}}
	coverAsyncInfoID    = windows.GUID{Data1: 0x36, Data4: [8]byte{0xc0, 0, 0, 0, 0, 0, 0, 0x46}}
)

type coverInterface struct{ table *[12]uintptr }

func coverHRESULT(hr uintptr) error {
	if int32(hr) < 0 {
		return fmt.Errorf("Windows.Data.Pdf HRESULT 0x%08x", uint32(hr))
	}
	return nil
}

//go:uintptrescapes
func (obj *coverInterface) call(slot int, args ...uintptr) error {
	hr, _, _ := syscall.SyscallN(obj.table[slot], append([]uintptr{uintptr(unsafe.Pointer(obj))}, args...)...)
	return coverHRESULT(hr)
}

func (obj *coverInterface) release() { syscall.SyscallN(obj.table[2], uintptr(unsafe.Pointer(obj))) }
func (obj *coverInterface) query(id *windows.GUID) (*coverInterface, error) {
	var result *coverInterface
	err := obj.call(0, uintptr(unsafe.Pointer(id)), uintptr(unsafe.Pointer(&result)))
	return result, err
}

// RoActivateInstance returns IInspectable. Query the required interface before
// accessing any slots beyond IInspectable, even for the default interface.
func coverClass(name string, id *windows.GUID, factory bool) (*coverInterface, error) {
	text, err := windows.UTF16FromString(name)
	if err != nil {
		return nil, err
	}
	var str uintptr
	hr, _, _ := coverCreateString.Call(uintptr(unsafe.Pointer(&text[0])), uintptr(len(text)-1), uintptr(unsafe.Pointer(&str)))
	if err = coverHRESULT(hr); err != nil {
		return nil, err
	}
	defer coverDeleteString.Call(str)
	var obj *coverInterface
	if factory {
		hr, _, _ = coverFactory.Call(str, uintptr(unsafe.Pointer(id)), uintptr(unsafe.Pointer(&obj)))
		return obj, coverHRESULT(hr)
	}
	hr, _, _ = coverActivate.Call(str, uintptr(unsafe.Pointer(&obj)))
	if err = coverHRESULT(hr); err != nil {
		return nil, err
	}
	defer obj.release()
	return obj.query(id)
}

// Wait on a bounded background worker, never the Wails UI thread. The result
// slot is shared by IAsyncAction (no output) and IAsyncOperation<PdfDocument>.
func (op *coverInterface) await(result **coverInterface) error {
	defer op.release()
	info, err := op.query(&coverAsyncInfoID)
	if err != nil {
		return err
	}
	defer info.release()
	deadline := time.Now().Add(20 * time.Second)
	for {
		var status int32
		if err = info.call(7, uintptr(unsafe.Pointer(&status))); err != nil {
			return err
		} // IAsyncInfo.Status
		if status != 0 { // GetResults also propagates cancellation and rendering errors.
			if result == nil {
				return op.call(8)
			}
			return op.call(8, uintptr(unsafe.Pointer(result)))
		}
		if time.Now().After(deadline) {
			_ = info.call(9) // Cancel
			return errors.New("Windows PDF 渲染超时")
		}
		time.Sleep(4 * time.Millisecond)
	}
}

func renderNativeCover(path string) ([]byte, error) {
	for _, proc := range []*windows.LazyProc{coverInitialize, coverUninitialize, coverCreateString, coverDeleteString, coverFactory, coverActivate, coverOpenFile, coverAsStream} {
		if err := proc.Find(); err != nil {
			return nil, err
		}
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	hr, _, _ := coverInitialize.Call(1) // RO_INIT_MULTITHREADED
	if err := coverHRESULT(hr); err != nil {
		return nil, err
	}
	defer coverUninitialize.Call()

	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	var input *coverInterface
	hr, _, _ = coverOpenFile.Call(uintptr(unsafe.Pointer(name)), 0, uintptr(unsafe.Pointer(&coverRandomStreamID)), uintptr(unsafe.Pointer(&input))) // read only
	if err = coverHRESULT(hr); err != nil {
		return nil, err
	}
	defer input.release()
	factory, err := coverClass("Windows.Data.Pdf.PdfDocument", &pdfStaticsID, true)
	if err != nil {
		return nil, err
	}
	defer factory.release()
	var load, doc, page *coverInterface
	if err = factory.call(8, uintptr(unsafe.Pointer(input)), uintptr(unsafe.Pointer(&load))); err != nil {
		return nil, err
	} // LoadFromStreamAsync
	if err = load.await(&doc); err != nil {
		return nil, err
	}
	defer doc.release()
	if err = doc.call(6, 0, uintptr(unsafe.Pointer(&page))); err != nil {
		return nil, err
	} // GetPage(0)
	defer page.release()

	var size struct{ Width, Height float32 }
	if err = page.call(10, uintptr(unsafe.Pointer(&size))); err != nil {
		return nil, err
	} // IPdfPage.Size
	w, h := float64(size.Width), float64(size.Height)
	if !(w > 0 && h > 0) || math.IsInf(w+h, 0) {
		return nil, errors.New("PDF 页面尺寸无效")
	}
	scale := math.Min(260/w, 280/h)
	opts, err := coverClass("Windows.Data.Pdf.PdfPageRenderOptions", &pdfOptionsID, false)
	if err != nil {
		return nil, err
	}
	defer opts.release()
	if err = opts.call(9, uintptr(max(1, math.Round(w*scale)))); err != nil {
		return nil, err
	} // DestinationWidth
	if err = opts.call(11, uintptr(max(1, math.Round(h*scale)))); err != nil {
		return nil, err
	} // DestinationHeight
	output, err := coverClass("Windows.Storage.Streams.InMemoryRandomAccessStream", &coverRandomStreamID, false)
	if err != nil {
		return nil, err
	}
	defer output.release()
	var action *coverInterface
	if err = page.call(7, uintptr(unsafe.Pointer(output)), uintptr(unsafe.Pointer(opts)), uintptr(unsafe.Pointer(&action))); err != nil {
		return nil, err
	} // RenderWithOptionsToStreamAsync
	if err = action.await(nil); err != nil {
		return nil, err
	}
	return output.coverJPEG()
}

// The native renderer defaults to lossless PNG. Keep that intermediate in
// memory and apply JPEG compression just once at the same quality as PDF.js.
func (output *coverInterface) coverJPEG() ([]byte, error) {
	var size uint64
	if err := output.call(6, uintptr(unsafe.Pointer(&size))); err != nil {
		return nil, err
	} // Size
	if size == 0 || size > 1<<20 {
		return nil, errors.New("PDF 缩略图大小异常")
	}
	var err error
	if unsafe.Sizeof(uintptr(0)) == 4 {
		err = output.call(11, 0, 0)
	} else {
		err = output.call(11, 0)
	} // Seek(uint64(0))
	if err != nil {
		return nil, err
	}
	var stream *coverInterface
	hr, _, _ := coverAsStream.Call(uintptr(unsafe.Pointer(output)), uintptr(unsafe.Pointer(&coverStreamID)), uintptr(unsafe.Pointer(&stream)))
	if err = coverHRESULT(hr); err != nil {
		return nil, err
	}
	defer stream.release()
	buf := make([]byte, size)
	var n uint32
	if err = stream.call(3, uintptr(unsafe.Pointer(&buf[0])), uintptr(size), uintptr(unsafe.Pointer(&n))); err != nil {
		return nil, err
	} // IStream.Read
	if uint64(n) != size {
		return nil, errors.New("PDF 缩略图读取不完整")
	}
	img, err := png.Decode(bytes.NewReader(buf))
	if err != nil {
		return nil, err
	}
	var encoded bytes.Buffer
	if err = jpeg.Encode(&encoded, img, &jpeg.Options{Quality: 82}); err != nil {
		return nil, err
	}
	return encoded.Bytes(), nil
}

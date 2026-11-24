//go:build windows

package phantom

import (
	"fmt"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Минимальный COM-вызов IMMDeviceEnumerator, чтобы получить endpoint ID
// устройства вывода «по умолчанию для связи» (communications). Chrome/WebRTC
// (Google Meet, Zoom, Teams) рендерит звук звонка именно туда, а обычные
// приложения (YouTube и т.п.) — в multimedia-default. Для loopback звонка
// нужен communications-endpoint.

type comGUID struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

var (
	clsidMMDeviceEnumerator = comGUID{0xBCDE0395, 0xE52F, 0x467C, [8]byte{0x8E, 0x3D, 0xC4, 0x57, 0x92, 0x91, 0x69, 0x2E}}
	iidIMMDeviceEnumerator  = comGUID{0xA95664D2, 0x9614, 0x4F35, [8]byte{0xA7, 0x46, 0xDE, 0x8D, 0xB6, 0x36, 0x17, 0xE6}}
)

const (
	eRender         = 0
	eCommunications = 2
	clsctxAll       = 0x17 // INPROC_SERVER|INPROC_HANDLER|LOCAL_SERVER|REMOTE_SERVER
	coinitApartment = 0x2
	rpcChangedMode  = 0x80010106
)

var (
	ole32 = windows.NewLazySystemDLL("ole32.dll")

	procCoInitializeEx   = ole32.NewProc("CoInitializeEx")
	procCoUninitialize   = ole32.NewProc("CoUninitialize")
	procCoCreateInstance = ole32.NewProc("CoCreateInstance")
	procCoTaskMemFree    = ole32.NewProc("CoTaskMemFree")
)

// comVtable — представление таблицы виртуальных методов COM-объекта.
type comVtable struct {
	methods [64]uintptr
}

// comObject — начало любого COM-интерфейса: указатель на vtable.
type comObject struct {
	vtbl *comVtable
}

// comCall вызывает метод COM-интерфейса по индексу в vtable.
func comCall(p unsafe.Pointer, index int, args ...uintptr) uintptr {
	fn := (*comObject)(p).vtbl.methods[index]
	all := append([]uintptr{uintptr(p)}, args...)
	ret, _, _ := syscall.SyscallN(fn, all...)
	return ret
}

func comRelease(p unsafe.Pointer) {
	if p != nil {
		comCall(p, 2) // IUnknown::Release
	}
}

// commDefaultRenderID возвращает endpoint ID устройства вывода «по умолчанию
// для связи». Пустая строка при неудаче (не ошибка приложения).
func commDefaultRenderID() (string, error) {
	hr, _, _ := procCoInitializeEx.Call(0, coinitApartment)
	uninit := int32(hr) >= 0
	if uninit {
		defer procCoUninitialize.Call()
	} else if uint32(hr) != rpcChangedMode {
		return "", fmt.Errorf("CoInitializeEx: 0x%08x", uint32(hr))
	}

	var enumPtr unsafe.Pointer
	hr, _, _ = procCoCreateInstance.Call(
		uintptr(unsafe.Pointer(&clsidMMDeviceEnumerator)),
		0,
		clsctxAll,
		uintptr(unsafe.Pointer(&iidIMMDeviceEnumerator)),
		uintptr(unsafe.Pointer(&enumPtr)),
	)
	if int32(hr) < 0 || enumPtr == nil {
		return "", fmt.Errorf("CoCreateInstance(MMDeviceEnumerator): 0x%08x", uint32(hr))
	}
	defer comRelease(enumPtr)

	// IMMDeviceEnumerator::GetDefaultAudioEndpoint(eRender, eCommunications, &dev).
	// Индексы vtable: IUnknown(0..2), EnumAudioEndpoints(3), GetDefaultAudioEndpoint(4).
	var devPtr unsafe.Pointer
	hr = comCall(enumPtr, 4, uintptr(eRender), uintptr(eCommunications), uintptr(unsafe.Pointer(&devPtr)))
	if int32(hr) < 0 || devPtr == nil {
		return "", fmt.Errorf("GetDefaultAudioEndpoint: 0x%08x", uint32(hr))
	}
	defer comRelease(devPtr)

	// IMMDevice::GetId(&idStr).
	// Индексы vtable: IUnknown(0..2), Activate(3), OpenPropertyStore(4), GetId(5).
	var idPtr unsafe.Pointer
	hr = comCall(devPtr, 5, uintptr(unsafe.Pointer(&idPtr)))
	if int32(hr) < 0 || idPtr == nil {
		return "", fmt.Errorf("IMMDevice::GetId: 0x%08x", uint32(hr))
	}
	defer procCoTaskMemFree.Call(uintptr(idPtr))

	return windows.UTF16PtrToString((*uint16)(idPtr)), nil
}

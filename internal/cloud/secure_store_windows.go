//go:build windows

package cloud

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

func protect(data []byte) ([]byte, error) {
	return cryptData(data, true)
}

func unprotect(data []byte) ([]byte, error) {
	return cryptData(data, false)
}

func cryptData(data []byte, encrypt bool) ([]byte, error) {
	if len(data) == 0 {
		return nil, fmt.Errorf("dpapi: empty input")
	}
	entropy := storeEntropy()
	in := windows.DataBlob{Size: uint32(len(data)), Data: &data[0]}
	ent := windows.DataBlob{Size: uint32(len(entropy)), Data: &entropy[0]}
	var out windows.DataBlob

	var err error
	if encrypt {
		err = windows.CryptProtectData(&in, nil, &ent, 0, nil, 0, &out)
	} else {
		err = windows.CryptUnprotectData(&in, nil, &ent, 0, nil, 0, &out)
	}
	if err != nil {
		return nil, fmt.Errorf("dpapi: %w", err)
	}
	defer func() {
		if out.Data != nil {
			_, _ = windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
		}
	}()

	res := make([]byte, out.Size)
	copy(res, unsafe.Slice(out.Data, out.Size))
	return res, nil
}

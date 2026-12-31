package main

import (
	"errors"
	"golang.org/x/sys/windows"
	"os/exec"
	"unsafe"
)

func migrateVault(vault) (any, error) {
	return nil, errors.New("Windows credentials already use DPAPI")
}

func checkProtection() error { return nil }

func protect(_ string, b []byte, decode bool) ([]byte, error) {
	if len(b) == 0 {
		return nil, errors.New("empty credential record")
	}
	in := windows.DataBlob{Size: uint32(len(b)), Data: &b[0]}
	var out windows.DataBlob
	var e error
	if decode {
		e = windows.CryptUnprotectData(&in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	} else {
		e = windows.CryptProtectData(&in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	}
	if e != nil {
		return nil, e
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	return append([]byte(nil), unsafe.Slice(out.Data, out.Size)...), nil
}
func browser(u string) error {
	return exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", u).Run()
}

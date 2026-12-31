package core

import (
	"os"
	"syscall"
)

// Same volume and file index as os.SameFile, looked up once per candidate.
func physicalID(path string) ([2]uint64, error) {
	f, e := os.Open(path)
	if e != nil {
		return [2]uint64{}, e
	}
	defer f.Close()
	return handleID(f, false)
}
func handleID(f *os.File, partial bool) ([2]uint64, error) {
	var info syscall.ByHandleFileInformation
	if e := syscall.GetFileInformationByHandle(syscall.Handle(f.Fd()), &info); e != nil {
		return [2]uint64{}, &os.PathError{Op: "file ID", Path: f.Name(), Err: e}
	}
	if partial && info.NumberOfLinks != 1 {
		return [2]uint64{}, os.ErrExist
	}
	return [2]uint64{uint64(info.VolumeSerialNumber), uint64(info.FileIndexHigh)<<32 | uint64(info.FileIndexLow)}, nil
}

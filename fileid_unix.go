//go:build !windows

package main

import (
	"os"
	"syscall"
)

func physicalID(path string) ([2]uint64, error) {
	fi, e := os.Stat(path)
	if e != nil {
		return [2]uint64{}, e
	}
	return statID(fi, false)
}
func handleID(f *os.File, partial bool) ([2]uint64, error) {
	fi, e := f.Stat()
	if e != nil {
		return [2]uint64{}, e
	}
	return statID(fi, partial)
}
func statID(fi os.FileInfo, partial bool) ([2]uint64, error) {
	st := fi.Sys().(*syscall.Stat_t)
	if partial && st.Nlink != 1 {
		return [2]uint64{}, os.ErrExist
	}
	return [2]uint64{uint64(st.Dev), uint64(st.Ino)}, nil
}

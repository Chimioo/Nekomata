//go:build windows

package obs

import (
	"syscall"

	"golang.org/x/sys/windows"
)

func freeBytes(path string) (uint64, error) {
	var free, total, avail uint64
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	if err := windows.GetDiskFreeSpaceEx(p, &free, &total, &avail); err != nil {
		return 0, err
	}
	return free, nil
}

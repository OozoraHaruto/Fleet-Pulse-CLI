package update

import (
	"os"
	"path/filepath"
	"syscall"
	"unsafe"
)

const (
	unixWriteAccess         = 2
	unixExecuteAccess       = 1
	linuxATFDCWD      int64 = -100
	linuxATEAccess          = 0x200
)

func canReplace(target string) bool {
	parent := filepath.Dir(target)
	path, err := syscall.BytePtrFromString(parent)
	if err != nil {
		return false
	}
	directoryFD := linuxATFDCWD
	_, _, errno := syscall.Syscall6(
		linuxFaccessat2Syscall,
		uintptr(directoryFD),
		uintptr(unsafe.Pointer(path)),
		unixWriteAccess|unixExecuteAccess,
		linuxATEAccess,
		0,
		0,
	)
	if !effectiveAccessAllowed(uintptr(errno)) {
		return false
	}
	parentInfo, err := os.Stat(parent)
	if err != nil || !parentInfo.IsDir() {
		return false
	}
	targetInfo, err := os.Stat(target)
	if err != nil {
		return false
	}
	parentStat, ok := parentInfo.Sys().(*syscall.Stat_t)
	if !ok {
		return false
	}
	targetStat, ok := targetInfo.Sys().(*syscall.Stat_t)
	if !ok {
		return false
	}
	return stickyReplacementAuthorized(parentInfo.Mode()&os.ModeSticky != 0, uint32(os.Geteuid()), parentStat.Uid, targetStat.Uid)
}

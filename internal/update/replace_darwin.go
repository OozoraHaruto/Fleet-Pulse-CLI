package update

import (
	"path/filepath"

	"golang.org/x/sys/unix"
)

const (
	darwinWriteAccess       = 2
	darwinExecuteAccess     = 1
	darwinDeleteAccess      = 1 << 12
	darwinDeleteChildAccess = 1 << 14
)

func canReplace(target string) bool {
	parent := filepath.Dir(target)
	if unix.Faccessat(unix.AT_FDCWD, parent, darwinWriteAccess|darwinExecuteAccess, unix.AT_EACCESS) != nil {
		return false
	}
	var targetStat unix.Stat_t
	if unix.Stat(target, &targetStat) != nil {
		return false
	}
	targetDeleteAllowed := unix.Faccessat(unix.AT_FDCWD, target, darwinDeleteAccess, unix.AT_EACCESS) == nil
	parentDeleteChildAllowed := unix.Faccessat(unix.AT_FDCWD, parent, darwinDeleteChildAccess, unix.AT_EACCESS) == nil
	return darwinReplacementAuthorized(targetDeleteAllowed, parentDeleteChildAllowed, targetStat.Flags)
}

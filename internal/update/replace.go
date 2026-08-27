package update

const darwinProtectedFileFlags = 0x00000002 | 0x00000004 | 0x00020000 | 0x00040000 | 0x00100000

func replacementAuthorized(checkSucceeded bool, authorized bool) bool {
	return checkSucceeded && authorized
}

func effectiveAccessAllowed(errno uintptr) bool {
	return errno == 0
}

func darwinReplacementAuthorized(targetDeleteAllowed bool, parentDeleteChildAllowed bool, targetFlags uint32) bool {
	return (targetDeleteAllowed || parentDeleteChildAllowed) && targetFlags&darwinProtectedFileFlags == 0
}

func stickyReplacementAuthorized(sticky bool, effectiveUID uint32, parentUID uint32, targetUID uint32) bool {
	return !sticky || effectiveUID == 0 || effectiveUID == parentUID || effectiveUID == targetUID
}

package update

import (
	"syscall"
	"unsafe"
)

const (
	windowsDeleteAccess          = 0x00010000
	windowsFileGenericRead       = 0x00120089
	windowsFileGenericWrite      = 0x00120116
	windowsFileGenericExecute    = 0x001200a0
	windowsFileAllAccess         = 0x001f01ff
	windowsTokenQueryAccess      = 0x0008
	windowsTokenDuplicateAccess  = 0x0002
	windowsSecurityImpersonation = 2
	windowsTokenImpersonation    = 2
	windowsSEFileObject          = 1
	windowsSecurityInformation   = 0x00000007
)

type windowsGenericMapping struct {
	GenericRead    uint32
	GenericWrite   uint32
	GenericExecute uint32
	GenericAll     uint32
}

type windowsLUID struct {
	LowPart  uint32
	HighPart int32
}

type windowsLUIDAndAttributes struct {
	LUID       windowsLUID
	Attributes uint32
}

type windowsPrivilegeSet struct {
	PrivilegeCount uint32
	Control        uint32
	Privilege      windowsLUIDAndAttributes
}

var (
	windowsAdvapi32                 = syscall.NewLazyDLL("advapi32.dll")
	windowsKernel32                 = syscall.NewLazyDLL("kernel32.dll")
	windowsGetNamedSecurityInfoProc = windowsAdvapi32.NewProc("GetNamedSecurityInfoW")
	windowsOpenProcessTokenProc     = windowsAdvapi32.NewProc("OpenProcessToken")
	windowsDuplicateTokenExProc     = windowsAdvapi32.NewProc("DuplicateTokenEx")
	windowsAccessCheckProc          = windowsAdvapi32.NewProc("AccessCheck")
	windowsLocalFreeProc            = windowsKernel32.NewProc("LocalFree")
)

func canReplace(target string) bool {
	path, err := syscall.UTF16PtrFromString(target)
	if err != nil {
		return false
	}
	var securityDescriptor uintptr
	status, _, _ := windowsGetNamedSecurityInfoProc.Call(
		uintptr(unsafe.Pointer(path)),
		windowsSEFileObject,
		windowsSecurityInformation,
		0,
		0,
		0,
		0,
		uintptr(unsafe.Pointer(&securityDescriptor)),
	)
	if status != 0 || securityDescriptor == 0 {
		return false
	}
	defer windowsLocalFreeProc.Call(securityDescriptor)

	process, _ := syscall.GetCurrentProcess()
	var processToken syscall.Handle
	ok, _, _ := windowsOpenProcessTokenProc.Call(
		uintptr(process),
		windowsTokenQueryAccess|windowsTokenDuplicateAccess,
		uintptr(unsafe.Pointer(&processToken)),
	)
	if ok == 0 {
		return false
	}
	defer syscall.CloseHandle(processToken)

	var impersonationToken syscall.Handle
	ok, _, _ = windowsDuplicateTokenExProc.Call(
		uintptr(processToken),
		windowsTokenQueryAccess,
		0,
		windowsSecurityImpersonation,
		windowsTokenImpersonation,
		uintptr(unsafe.Pointer(&impersonationToken)),
	)
	if ok == 0 {
		return false
	}
	defer syscall.CloseHandle(impersonationToken)

	mapping := windowsGenericMapping{
		GenericRead:    windowsFileGenericRead,
		GenericWrite:   windowsFileGenericWrite,
		GenericExecute: windowsFileGenericExecute,
		GenericAll:     windowsFileAllAccess,
	}
	privileges := windowsPrivilegeSet{}
	privilegesLength := uint32(unsafe.Sizeof(privileges))
	var grantedAccess uint32
	var accessStatus uint32
	ok, _, _ = windowsAccessCheckProc.Call(
		securityDescriptor,
		uintptr(impersonationToken),
		windowsDeleteAccess,
		uintptr(unsafe.Pointer(&mapping)),
		uintptr(unsafe.Pointer(&privileges)),
		uintptr(unsafe.Pointer(&privilegesLength)),
		uintptr(unsafe.Pointer(&grantedAccess)),
		uintptr(unsafe.Pointer(&accessStatus)),
	)
	return replacementAuthorized(ok != 0, accessStatus != 0 && grantedAccess&windowsDeleteAccess != 0)
}

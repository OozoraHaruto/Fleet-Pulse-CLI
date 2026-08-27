//go:build windows

package update

import (
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

type stagedFilesystemRoot struct {
	handle windows.Handle
	name   string
}

func validateAndOpenStagedFilesystem(manifest ApplyManifest, style manifestPathStyle) (root stagedFilesystemRoot, err error) {
	if style != manifestPathWindows {
		return root, fmt.Errorf("target path style does not match host operating system")
	}
	rootHandle, err := openWindowsPath(manifest.TempRoot, true)
	if err != nil {
		return root, fmt.Errorf("open temporary root %q: %w", manifest.TempRoot, err)
	}
	keepRoot := false
	defer func() {
		if !keepRoot {
			err = errors.Join(err, wrapCloseError("close temporary root", manifest.TempRoot, windows.CloseHandle(rootHandle)))
		}
	}()
	if err := validateWindowsPrivateDirectory(rootHandle, manifest.TempRoot); err != nil {
		return root, err
	}
	for _, field := range []struct {
		name      string
		value     string
		directory bool
	}{
		{name: "source", value: manifest.SourcePath},
		{name: "installer", value: manifest.InstallerPath},
		{name: "result parent", value: filepath.Dir(manifest.ResultPath), directory: true},
	} {
		if err := validateWindowsPathHandles(manifest.TempRoot, field.value, field.directory); err != nil {
			return root, fmt.Errorf("validate %s path %q: %w", field.name, field.value, err)
		}
	}
	keepRoot = true
	return stagedFilesystemRoot{handle: rootHandle, name: manifest.TempRoot}, nil
}

func validateWindowsPrivateDirectory(handle windows.Handle, name string) error {
	if err := rejectWindowsReparseHandle(handle, name); err != nil {
		return err
	}
	descriptor, err := windows.GetSecurityInfo(handle, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return fmt.Errorf("read security for %q: %w", name, err)
	}
	owner, _, err := descriptor.Owner()
	if err != nil {
		return fmt.Errorf("read owner for %q: %w", name, err)
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return fmt.Errorf("read current user: %w", err)
	}
	if !owner.Equals(user.User.Sid) {
		return fmt.Errorf("directory %q is not owned by current user", name)
	}
	dacl, _, err := descriptor.DACL()
	if err != nil || dacl == nil {
		return fmt.Errorf("directory %q has no restrictive DACL", name)
	}
	aces := make([]windowsDACLACE, 0, dacl.AceCount)
	trusted := make([]bool, 0, dacl.AceCount)
	for index := uint32(0); index < uint32(dacl.AceCount); index++ {
		ace, aceErr := windowsDACLACEAt(dacl, index)
		if aceErr != nil {
			return fmt.Errorf("read DACL for %q: %w", name, aceErr)
		}
		aceTrusted := false
		if ace.aceType == windowsAccessAllowedACEType || ace.aceType == windowsAccessDeniedACEType {
			if len(ace.sid) == 0 {
				return fmt.Errorf("directory %q has an ACE without a principal", name)
			}
			sid := (*windows.SID)(unsafe.Pointer(&ace.sid[0]))
			aceTrusted = sid.Equals(user.User.Sid) || sid.IsWellKnown(windows.WinLocalSystemSid) || sid.IsWellKnown(windows.WinBuiltinAdministratorsSid)
		}
		aces = append(aces, ace)
		trusted = append(trusted, aceTrusted)
	}
	if err := validateWindowsManifestParentDACL(aces, trusted); err != nil {
		return fmt.Errorf("directory %q: %w", name, err)
	}
	return nil
}

func windowsDACLACEAt(dacl *windows.ACL, index uint32) (windowsDACLACE, error) {
	var raw *windows.ACCESS_ALLOWED_ACE
	if err := windows.GetAce(dacl, index, &raw); err != nil {
		return windowsDACLACE{}, err
	}
	size := int(raw.Header.AceSize)
	if size < 4 {
		return windowsDACLACE{}, fmt.Errorf("DACL ACE has invalid size %d", size)
	}
	var record []byte
	header := (*reflect.SliceHeader)(unsafe.Pointer(&record))
	header.Data = uintptr(unsafe.Pointer(raw))
	header.Len = size
	header.Cap = size
	return parseWindowsDACLACE(record)
}

func validateWindowsPathHandles(root string, name string, directory bool) error {
	current := root
	if !equalManifestPath(manifestPathWindows, root, name) {
		relative := strings.TrimPrefix(strings.ToLower(name), strings.ToLower(root+`\`))
		parts := strings.Split(relative, `\`)
		for index, part := range parts {
			current = filepath.Join(current, part)
			handle, err := openWindowsPath(current, index < len(parts)-1 || directory)
			if err != nil {
				return err
			}
			reparseErr := rejectWindowsReparseHandle(handle, current)
			closeErr := windows.CloseHandle(handle)
			if reparseErr != nil || closeErr != nil {
				return errors.Join(reparseErr, wrapCloseError("close path", current, closeErr))
			}
		}
		return nil
	}
	handle, err := openWindowsPath(current, true)
	if err != nil {
		return err
	}
	reparseErr := rejectWindowsReparseHandle(handle, current)
	return errors.Join(reparseErr, wrapCloseError("close path", current, windows.CloseHandle(handle)))
}

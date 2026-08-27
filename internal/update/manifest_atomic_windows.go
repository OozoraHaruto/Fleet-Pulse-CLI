//go:build windows

package update

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

func writeManifestAtomic(name string, root stagedFilesystemRoot, entries []manifestEntry) (err error) {
	tempRoot := root.name
	defer func() {
		err = errors.Join(err, wrapCloseError("close temporary root", tempRoot, windows.CloseHandle(root.handle)))
	}()
	parent := filepath.Dir(name)
	for current := parent; ; current = filepath.Dir(current) {
		handle, openErr := openWindowsPath(current, true)
		if openErr != nil {
			return fmt.Errorf("open manifest parent %q: %w", current, openErr)
		}
		validationErr := validateWindowsPrivateDirectory(handle, current)
		closeErr := windows.CloseHandle(handle)
		if validationErr != nil || closeErr != nil {
			return errors.Join(validationErr, wrapCloseError("close manifest parent", current, closeErr))
		}
		if equalManifestPath(manifestPathWindows, current, tempRoot) {
			break
		}
	}
	parentHandle, err := openWindowsManifestParent(parent)
	if err != nil {
		return fmt.Errorf("open manifest parent %q: %w", parent, err)
	}
	defer func() {
		err = errors.Join(err, wrapCloseError("close manifest parent", parent, windows.CloseHandle(parentHandle)))
	}()
	if err := validateWindowsPrivateDirectory(parentHandle, parent); err != nil {
		return fmt.Errorf("validate manifest parent: %w", err)
	}
	pointer, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return fmt.Errorf("encode manifest path: %w", err)
	}
	handle, err := windows.CreateFile(pointer, windows.GENERIC_WRITE, 0, nil, windows.CREATE_NEW, windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return fmt.Errorf("create manifest %q: %w", name, err)
	}
	file := os.NewFile(uintptr(handle), name)
	closed := false
	committed := false
	defer func() {
		if !closed {
			err = errors.Join(err, wrapCloseError("close manifest", name, file.Close()))
			closed = true
		}
		if !committed {
			if removeErr := os.Remove(name); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
				err = errors.Join(err, fmt.Errorf("remove manifest %q: %w", name, removeErr))
			}
		}
	}()
	for _, entry := range entries {
		if _, err := io.WriteString(file, entry.key+"\t"+entry.value+"\n"); err != nil {
			return fmt.Errorf("write manifest %q: %w", name, err)
		}
	}
	if err := file.Sync(); err != nil {
		return fmt.Errorf("sync manifest %q: %w", name, err)
	}
	if err := file.Close(); err != nil {
		closed = true
		return fmt.Errorf("close manifest %q: %w", name, err)
	}
	closed = true
	committed = true
	return nil
}

func openWindowsManifestParent(name string) (windows.Handle, error) {
	pointer, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return 0, err
	}
	return windows.CreateFile(pointer, windows.FILE_READ_ATTRIBUTES|windows.READ_CONTROL, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
}

func openWindowsPath(name string, directory bool) (windows.Handle, error) {
	pointer, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return 0, err
	}
	flags := uint32(windows.FILE_FLAG_OPEN_REPARSE_POINT)
	if directory {
		flags |= windows.FILE_FLAG_BACKUP_SEMANTICS
	}
	return windows.CreateFile(pointer, windows.FILE_READ_ATTRIBUTES|windows.READ_CONTROL, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, flags, 0)
}

func rejectWindowsReparseHandle(handle windows.Handle, name string) error {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &info); err != nil {
		return fmt.Errorf("inspect path %q: %w", name, err)
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return fmt.Errorf("path %q is a reparse point", name)
	}
	return nil
}

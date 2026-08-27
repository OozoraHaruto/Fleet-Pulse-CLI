//go:build !windows

package update

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

type manifestUnixOps struct {
	fsync    func(int) error
	unlinkat func(int, string, int) error
}

func writeManifestAtomic(name string, root stagedFilesystemRoot, entries []manifestEntry) error {
	return writeManifestAtomicWithOps(name, root, entries, manifestUnixOps{fsync: unix.Fsync, unlinkat: unix.Unlinkat})
}

func writeManifestAtomicWithOps(name string, root stagedFilesystemRoot, entries []manifestEntry, ops manifestUnixOps) (err error) {
	rootFD := root.fd
	tempRoot := root.name
	defer func() {
		err = errors.Join(err, wrapCloseError("close temporary root", tempRoot, unix.Close(rootFD)))
	}()
	relative, err := filepath.Rel(tempRoot, name)
	if err != nil || relative == "." || relative == ".." || filepath.IsAbs(relative) {
		return fmt.Errorf("manifest path %q is not relative to temporary root %q", name, tempRoot)
	}
	parts := splitNativePath(relative)
	if len(parts) == 0 {
		return fmt.Errorf("manifest path %q has no file name", name)
	}
	parentFD := rootFD
	opened := make([]int, 0, len(parts)-1)
	defer func() {
		for index := len(opened) - 1; index >= 0; index-- {
			err = errors.Join(err, wrapCloseError("close manifest parent", name, unix.Close(opened[index])))
		}
	}()
	for _, part := range parts[:len(parts)-1] {
		fd, openErr := unix.Openat(parentFD, part, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if openErr != nil {
			return fmt.Errorf("open manifest parent component %q: %w", part, openErr)
		}
		opened = append(opened, fd)
		parentFD = fd
	}
	final := parts[len(parts)-1]
	fd, err := unix.Openat(parentFD, final, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return fmt.Errorf("create manifest %q: %w", name, err)
	}
	file := os.NewFile(uintptr(fd), final)
	closed := false
	committed := false
	defer func() {
		if !closed {
			err = errors.Join(err, wrapCloseError("close manifest", name, file.Close()))
			closed = true
		}
		if !committed {
			if removeErr := ops.unlinkat(parentFD, final, 0); removeErr != nil && !errors.Is(removeErr, unix.ENOENT) {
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
	if err := commitManifestUnix(parentFD, final, ops); err != nil {
		return err
	}
	return nil
}

func commitManifestUnix(parentFD int, final string, ops manifestUnixOps) error {
	if err := ops.fsync(parentFD); err != nil {
		removeErr := ops.unlinkat(parentFD, final, 0)
		if errors.Is(removeErr, unix.ENOENT) {
			removeErr = nil
		}
		if removeErr != nil {
			return errors.Join(
				fmt.Errorf("sync manifest parent: %w", err),
				fmt.Errorf("remove manifest %q failed; recovery required: %w", final, removeErr),
			)
		}
		return errors.Join(
			fmt.Errorf("sync manifest parent: %w", err),
			wrapManifestResyncError(ops.fsync(parentFD)),
		)
	}
	return nil
}

func wrapManifestResyncError(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("re-sync manifest parent after removal: %w", err)
}

func splitNativePath(name string) []string {
	var parts []string
	for name != "." && name != string(filepath.Separator) {
		directory, file := filepath.Split(name)
		if file != "" {
			parts = append([]string{file}, parts...)
		}
		name = filepath.Clean(directory)
	}
	return parts
}

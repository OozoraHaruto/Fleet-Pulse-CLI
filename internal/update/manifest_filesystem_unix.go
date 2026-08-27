//go:build !windows

package update

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

type stagedFilesystemRoot struct {
	fd   int
	name string
}

type manifestUnixValidationOps struct {
	open   func(string, int, uint32) (int, error)
	openat func(int, string, int, uint32) (int, error)
	fstat  func(int, *unix.Stat_t) error
	close  func(int) error
}

func validateAndOpenStagedFilesystem(manifest ApplyManifest, style manifestPathStyle) (stagedFilesystemRoot, error) {
	return validateAndOpenStagedFilesystemWithOps(manifest, style, manifestUnixValidationOps{
		open: unix.Open, openat: unix.Openat, fstat: unix.Fstat, close: unix.Close,
	})
}

func validateAndOpenStagedFilesystemWithOps(manifest ApplyManifest, style manifestPathStyle, ops manifestUnixValidationOps) (root stagedFilesystemRoot, err error) {
	if style != manifestPathUnix {
		return root, fmt.Errorf("target path style does not match host operating system")
	}
	base := filepath.Clean(os.TempDir())
	relativeRoot, err := filepath.Rel(base, manifest.TempRoot)
	if err != nil || relativeRoot == "." || relativeRoot == ".." || filepath.IsAbs(relativeRoot) || strings.HasPrefix(relativeRoot, ".."+string(filepath.Separator)) {
		return root, fmt.Errorf("temporary root %q is outside temporary base %q", manifest.TempRoot, base)
	}
	current, err := ops.open(base, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return root, fmt.Errorf("open temporary base %q: %w", base, err)
	}
	keepCurrent := false
	defer func() {
		if !keepCurrent {
			err = errors.Join(err, wrapCloseError("close temporary filesystem walk", manifest.TempRoot, ops.close(current)))
		}
	}()
	currentUID := uint32(os.Geteuid())
	if err := validateUnixDirectoryFD(current, base, currentUID, false, ops.fstat); err != nil {
		return root, err
	}
	parts := strings.Split(relativeRoot, string(filepath.Separator))
	currentName := base
	for index, part := range parts {
		next, openErr := ops.openat(current, part, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if openErr != nil {
			return root, fmt.Errorf("open temporary path component %q: %w", part, openErr)
		}
		previous := current
		current = next
		if closeErr := ops.close(previous); closeErr != nil {
			return root, fmt.Errorf("close temporary path component %q: %w", currentName, closeErr)
		}
		currentName = filepath.Join(currentName, part)
		if err := validateUnixDirectoryFD(current, currentName, currentUID, index == len(parts)-1, ops.fstat); err != nil {
			return root, err
		}
	}
	root = stagedFilesystemRoot{fd: current, name: manifest.TempRoot}
	for _, field := range []struct {
		name  string
		value string
	}{
		{name: "source", value: manifest.SourcePath},
		{name: "installer", value: manifest.InstallerPath},
	} {
		relative := strings.TrimPrefix(field.value, manifest.TempRoot+string(filepath.Separator))
		fd, openErr := openatNoFollowWithOps(root.fd, relative, false, ops)
		if openErr != nil {
			return stagedFilesystemRoot{}, fmt.Errorf("open %s path %q without following links: %w", field.name, field.value, openErr)
		}
		var stat unix.Stat_t
		statErr := ops.fstat(fd, &stat)
		closeErr := ops.close(fd)
		if statErr != nil {
			return stagedFilesystemRoot{}, fmt.Errorf("inspect %s path %q: %w", field.name, field.value, statErr)
		}
		if closeErr != nil {
			return stagedFilesystemRoot{}, fmt.Errorf("close %s path %q: %w", field.name, field.value, closeErr)
		}
		if stat.Mode&unix.S_IFMT != unix.S_IFREG {
			return stagedFilesystemRoot{}, fmt.Errorf("%s path %q is not a regular file", field.name, field.value)
		}
	}
	resultParent := filepath.Dir(manifest.ResultPath)
	relativeParent := strings.TrimPrefix(resultParent, manifest.TempRoot+string(filepath.Separator))
	if relativeParent != "." && relativeParent != "" && relativeParent != resultParent {
		fd, openErr := openatNoFollowWithOps(root.fd, relativeParent, true, ops)
		if openErr != nil {
			return stagedFilesystemRoot{}, fmt.Errorf("open result parent %q without following links: %w", resultParent, openErr)
		}
		var parentStat unix.Stat_t
		statErr := ops.fstat(fd, &parentStat)
		closeErr := ops.close(fd)
		if statErr != nil {
			return stagedFilesystemRoot{}, fmt.Errorf("inspect result parent %q: %w", resultParent, statErr)
		}
		if closeErr != nil {
			return stagedFilesystemRoot{}, fmt.Errorf("close result parent %q: %w", resultParent, closeErr)
		}
		if parentStat.Mode&unix.S_IFMT != unix.S_IFDIR {
			return stagedFilesystemRoot{}, fmt.Errorf("result parent %q is not a directory", resultParent)
		}
	}
	resultLeafRelative := strings.TrimPrefix(manifest.ResultPath, manifest.TempRoot+string(filepath.Separator))
	fd, openErr := openatNoFollowWithOps(root.fd, resultLeafRelative, false, ops)
	if openErr != nil {
		if !errors.Is(openErr, unix.ENOENT) {
			return stagedFilesystemRoot{}, fmt.Errorf("open result leaf %q without following links: %w", manifest.ResultPath, openErr)
		}
	} else {
		var leafStat unix.Stat_t
		statErr := ops.fstat(fd, &leafStat)
		closeErr := ops.close(fd)
		if statErr != nil {
			return stagedFilesystemRoot{}, fmt.Errorf("inspect result leaf %q: %w", manifest.ResultPath, statErr)
		}
		if closeErr != nil {
			return stagedFilesystemRoot{}, fmt.Errorf("close result leaf %q: %w", manifest.ResultPath, closeErr)
		}
		if leafStat.Mode&unix.S_IFMT != unix.S_IFREG {
			return stagedFilesystemRoot{}, fmt.Errorf("result leaf %q is not a regular file", manifest.ResultPath)
		}
	}
	keepCurrent = true
	return root, nil
}

func validateUnixDirectoryFD(fd int, name string, currentUID uint32, root bool, fstat func(int, *unix.Stat_t) error) error {
	var stat unix.Stat_t
	if err := fstat(fd, &stat); err != nil {
		return fmt.Errorf("inspect temporary path component %q: %w", name, err)
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFDIR {
		return fmt.Errorf("temporary path component %q is not a directory", name)
	}
	sticky := stat.Mode&unix.S_ISVTX != 0
	if root {
		if stat.Uid != currentUID {
			return fmt.Errorf("temporary root %q is not owned by the current user", name)
		}
		if stat.Mode&0o077 != 0 {
			return fmt.Errorf("temporary root %q permissions are not private", name)
		}
		return nil
	}
	if !unixAncestorAuthorized(currentUID, stat.Uid, sticky) {
		return fmt.Errorf("temporary ancestor %q is not owned by the current user or a trusted sticky root", name)
	}
	if !sticky && stat.Mode&0o022 != 0 {
		return fmt.Errorf("temporary ancestor %q is writable by another user", name)
	}
	return nil
}

func unixAncestorAuthorized(currentUID uint32, ancestorUID uint32, sticky bool) bool {
	if ancestorUID == currentUID {
		return true
	}
	return sticky && ancestorUID == 0
}

func openatNoFollowWithOps(rootFD int, relative string, directory bool, ops manifestUnixValidationOps) (int, error) {
	parts := strings.Split(filepath.Clean(relative), string(filepath.Separator))
	current := rootFD
	for index, part := range parts {
		flags := unix.O_RDONLY | unix.O_NOFOLLOW | unix.O_CLOEXEC
		if index < len(parts)-1 || directory {
			flags |= unix.O_DIRECTORY
		}
		fd, err := ops.openat(current, part, flags, 0)
		if current != rootFD {
			closeErr := ops.close(current)
			if err == nil && closeErr != nil {
				_ = ops.close(fd)
				return -1, closeErr
			}
		}
		if err != nil {
			return -1, err
		}
		current = fd
	}
	return current, nil
}

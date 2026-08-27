//go:build !windows

package update

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestValidateAndOpenStagedFilesystemKeepsValidatedRootAfterPathSwap(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "stage")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatalf("Mkdir(%q) error = %v", root, err)
	}
	manifest := validManifestIn(t, root, "linux")
	rootFD, err := validateAndOpenStagedFilesystemWithOps(manifest, manifestPathUnix, manifestUnixValidationOps{
		open: unix.Open,
		openat: func(dirfd int, name string, flags int, mode uint32) (int, error) {
			fd, err := unix.Openat(dirfd, name, flags, mode)
			if err == nil && name == "stage" {
				moved := filepath.Join(base, "validated-stage")
				if renameErr := os.Rename(root, moved); renameErr != nil {
					t.Fatalf("Rename(%q, %q) error = %v", root, moved, renameErr)
				}
				if mkdirErr := os.Mkdir(root, 0o700); mkdirErr != nil {
					t.Fatalf("Mkdir replacement %q error = %v", root, mkdirErr)
				}
			}
			return fd, err
		},
		fstat: unix.Fstat,
		close: unix.Close,
	})
	if err != nil {
		t.Fatalf("validateAndOpenStagedFilesystemWithOps() error = %v", err)
	}
	defer unix.Close(rootFD.fd)
	fd, err := unix.Openat(rootFD.fd, "fleetpulse", unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatalf("Openat(validated root, fleetpulse) error = %v", err)
	}
	if err := unix.Close(fd); err != nil {
		t.Fatalf("Close(fleetpulse) error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "fleetpulse")); !os.IsNotExist(err) {
		t.Fatalf("Stat(replacement fleetpulse) error = %v, want not exist", err)
	}
}

func TestValidateAndOpenStagedFilesystemClosesEachOwnedDescriptorOnceOnAncestorCloseError(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "stage")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatalf("Mkdir(%q) error = %v", root, err)
	}
	manifest := validManifestIn(t, root, "linux")
	closeFailure := errors.New("close ancestor")
	closeCalls := make(map[int]int)
	baseFD := -1
	rootFD := -1
	_, err := validateAndOpenStagedFilesystemWithOps(manifest, manifestPathUnix, manifestUnixValidationOps{
		open: func(name string, flags int, mode uint32) (int, error) {
			fd, err := unix.Open(name, flags, mode)
			if err == nil {
				baseFD = fd
			}
			return fd, err
		},
		openat: func(dirfd int, name string, flags int, mode uint32) (int, error) {
			fd, err := unix.Openat(dirfd, name, flags, mode)
			if err == nil && dirfd == baseFD {
				rootFD = fd
			}
			return fd, err
		},
		fstat: unix.Fstat,
		close: func(fd int) error {
			closeCalls[fd]++
			closeErr := unix.Close(fd)
			if fd == baseFD {
				return errors.Join(closeErr, closeFailure)
			}
			return closeErr
		},
	})
	if !errors.Is(err, closeFailure) {
		t.Fatalf("validateAndOpenStagedFilesystemWithOps() error = %v, want %v", err, closeFailure)
	}
	if got := closeCalls[baseFD]; got != 1 {
		t.Errorf("close calls for ancestor descriptor %d = %d, want 1", baseFD, got)
	}
	if got := closeCalls[rootFD]; got != 1 {
		t.Errorf("close calls for next descriptor %d = %d, want 1", rootFD, got)
	}
}

func TestUnixAncestorOwnershipDecision(t *testing.T) {
	tests := map[string]struct {
		currentUID  uint32
		ancestorUID uint32
		sticky      bool
		want        bool
	}{
		"non-sticky owned by current user": {currentUID: 1000, ancestorUID: 1000, want: true},
		"non-sticky root-owned":            {currentUID: 1000, ancestorUID: 0, want: false},
		"non-sticky attacker-owned":        {currentUID: 1000, ancestorUID: 1001, want: false},
		"sticky root-owned":                {currentUID: 1000, ancestorUID: 0, sticky: true, want: true},
		"sticky current-user-owned":        {currentUID: 1000, ancestorUID: 1000, sticky: true, want: true},
		"sticky attacker-owned":            {currentUID: 1000, ancestorUID: 1001, sticky: true, want: false},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if got := unixAncestorAuthorized(tc.currentUID, tc.ancestorUID, tc.sticky); got != tc.want {
				t.Errorf("unixAncestorAuthorized(%d, %d, %v) = %v, want %v", tc.currentUID, tc.ancestorUID, tc.sticky, got, tc.want)
			}
		})
	}
}

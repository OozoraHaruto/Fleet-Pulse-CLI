//go:build !windows

package update

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestWriteManifestUnixDirectorySyncRollback(t *testing.T) {
	root := t.TempDir()
	manifest := validManifestIn(t, root, "linux")
	syncErr := errors.New("directory sync failed")
	syncCalls := 0
	unlinkCalls := 0
	ops := manifestUnixOps{
		fsync: func(fd int) error {
			syncCalls++
			if syncCalls == 1 {
				return syncErr
			}
			return unix.Fsync(fd)
		},
		unlinkat: func(fd int, name string, flags int) error {
			unlinkCalls++
			return unix.Unlinkat(fd, name, flags)
		},
	}

	manifestPath := filepath.Join(root, "apply.manifest")
	entries, _, err := validateManifest(manifest)
	if err != nil {
		t.Fatalf("validateManifest() error = %v", err)
	}
	rootFD, err := validateAndOpenStagedFilesystem(manifest, manifestPathUnix)
	if err != nil {
		t.Fatalf("validateAndOpenStagedFilesystem() error = %v", err)
	}
	if err := writeManifestAtomicWithOps(manifestPath, rootFD, entries, ops); !errors.Is(err, syncErr) {
		t.Fatalf("writeManifestAtomicWithOps() error = %v, want errors.Is(%v)", err, syncErr)
	}
	if syncCalls != 2 {
		t.Errorf("directory fsync calls = %d, want 2", syncCalls)
	}
	if unlinkCalls != 1 {
		t.Errorf("manifest unlink calls = %d, want 1", unlinkCalls)
	}
	if _, err := os.Lstat(manifestPath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Lstat(%q) error = %v, want failed manifest removed", manifestPath, err)
	}
}

func TestManifestUnixDirectorySyncRollbackOrdersSingleRemovalBeforeResync(t *testing.T) {
	syncErr := errors.New("directory sync failed")
	resyncErr := errors.New("directory resync failed")
	var calls []string
	ops := manifestUnixOps{
		fsync: func(int) error {
			calls = append(calls, "fsync")
			if len(calls) == 1 {
				return syncErr
			}
			return resyncErr
		},
		unlinkat: func(int, string, int) error {
			calls = append(calls, "unlink")
			return nil
		},
	}

	err := commitManifestUnix(1, "apply.manifest", ops)
	for _, want := range []error{syncErr, resyncErr} {
		if !errors.Is(err, want) {
			t.Errorf("commitManifestUnix() error = %v, want errors.Is(%v)", err, want)
		}
	}
	wantCalls := []string{"fsync", "unlink", "fsync"}
	if !slices.Equal(calls, wantCalls) {
		t.Errorf("commitManifestUnix() calls = %v, want %v", calls, wantCalls)
	}
}

func TestManifestUnixDirectorySyncRollbackLeavesFileWhenRemovalFails(t *testing.T) {
	syncErr := errors.New("directory sync failed")
	removeErr := errors.New("remove failed")
	var calls []string
	ops := manifestUnixOps{
		fsync: func(int) error {
			calls = append(calls, "fsync")
			return syncErr
		},
		unlinkat: func(int, string, int) error {
			calls = append(calls, "unlink")
			return removeErr
		},
	}

	err := commitManifestUnix(1, "apply.manifest", ops)
	for _, want := range []error{syncErr, removeErr} {
		if !errors.Is(err, want) {
			t.Errorf("commitManifestUnix() error = %v, want errors.Is(%v)", err, want)
		}
	}
	if !strings.Contains(err.Error(), "recovery required") {
		t.Errorf("commitManifestUnix() error = %v, want recovery-required error", err)
	}
	wantCalls := []string{"fsync", "unlink"}
	if !slices.Equal(calls, wantCalls) {
		t.Errorf("commitManifestUnix() calls = %v, want %v", calls, wantCalls)
	}
}

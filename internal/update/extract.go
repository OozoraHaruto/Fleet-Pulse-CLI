package update

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path"
	"path/filepath"
	"strings"
)

const (
	maxArchiveEntries    = 128
	maxUncompressedBytes = int64(512 << 20)
)

type archiveFile interface {
	io.Reader
	io.ReaderAt
	io.Closer
	Stat() (os.FileInfo, error)
}

var openArchiveFile = func(name string) (archiveFile, error) {
	return os.Open(name)
}

type StagedPackage struct {
	Root          string
	BinaryPath    string
	HelperPath    string
	InstallerPath string
}

func ExtractPackage(archivePath string, destination string, artifact Artifact) (staged StagedPackage, err error) {
	defer func() {
		if err != nil {
			if removeErr := os.RemoveAll(destination); removeErr != nil {
				err = errors.Join(err, fmt.Errorf("remove extraction destination %q: %w", destination, removeErr))
			}
			staged = StagedPackage{}
		}
	}()

	if err = validateArtifactLayout(artifact); err != nil {
		return StagedPackage{}, err
	}
	if err = os.RemoveAll(destination); err != nil {
		return StagedPackage{}, fmt.Errorf("remove extraction destination %q: %w", destination, err)
	}
	if err = os.MkdirAll(destination, 0o700); err != nil {
		return StagedPackage{}, fmt.Errorf("create extraction destination %q: %w", destination, err)
	}

	switch {
	case strings.HasSuffix(artifact.ArchiveName, ".tar.gz"):
		err = extractTarGz(archivePath, destination, artifact.PackageDir)
	case strings.HasSuffix(artifact.ArchiveName, ".zip"):
		err = extractZip(archivePath, destination, artifact.PackageDir)
	default:
		err = fmt.Errorf("extract package: unsupported archive %q", artifact.ArchiveName)
	}
	if err != nil {
		return StagedPackage{}, err
	}

	root := filepath.Join(destination, artifact.PackageDir)
	staged = StagedPackage{
		Root:          root,
		BinaryPath:    filepath.Join(root, artifact.BinaryName),
		HelperPath:    filepath.Join(root, artifact.HelperName),
		InstallerPath: filepath.Join(root, artifact.InstallerName),
	}
	for _, requiredPath := range []string{staged.BinaryPath, staged.HelperPath, staged.InstallerPath} {
		info, statErr := os.Lstat(requiredPath)
		if statErr != nil {
			return StagedPackage{}, fmt.Errorf("validate staged file %q: %w", requiredPath, statErr)
		}
		if !info.Mode().IsRegular() {
			return StagedPackage{}, fmt.Errorf("validate staged file %q: not a regular file", requiredPath)
		}
	}
	if artifact.TargetOS != "windows" {
		for _, executablePath := range []string{staged.BinaryPath, staged.HelperPath, staged.InstallerPath} {
			if chmodErr := os.Chmod(executablePath, 0o755); chmodErr != nil {
				return StagedPackage{}, fmt.Errorf("set executable mode on %q: %w", executablePath, chmodErr)
			}
		}
	}
	return staged, nil
}

func validateArtifactLayout(artifact Artifact) error {
	if artifact.PackageDir == "" || (artifact.TargetOS != "linux" && artifact.TargetOS != "darwin" && artifact.TargetOS != "windows") {
		return fmt.Errorf("extract package: invalid artifact layout")
	}
	cleanPackage, err := validateArchivePath(artifact.PackageDir, artifact.PackageDir)
	if err != nil || cleanPackage != artifact.PackageDir {
		return fmt.Errorf("extract package: invalid package directory %q", artifact.PackageDir)
	}
	for _, name := range []string{artifact.BinaryName, artifact.HelperName, artifact.InstallerName} {
		if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `:/\\`) || hasVolumeName(name) {
			return fmt.Errorf("extract package: invalid staged file name %q", name)
		}
	}
	return nil
}

func extractTarGz(archivePath string, destination string, packageDir string) (err error) {
	archive, err := openArchiveFile(archivePath)
	if err != nil {
		return fmt.Errorf("extract tar.gz: open %q: %w", archivePath, err)
	}
	defer func() {
		err = errors.Join(err, wrapCloseError("close archive", archivePath, archive.Close()))
	}()
	gzipReader, err := gzip.NewReader(archive)
	if err != nil {
		return fmt.Errorf("extract tar.gz: open gzip stream %q: %w", archivePath, err)
	}
	defer func() {
		err = errors.Join(err, wrapCloseError("close gzip stream", archivePath, gzipReader.Close()))
	}()

	tarReader := tar.NewReader(gzipReader)
	seen := make(map[string]struct{})
	entries := 0
	var total int64
	for {
		header, nextErr := tarReader.Next()
		if nextErr == io.EOF {
			break
		}
		if nextErr != nil {
			return fmt.Errorf("extract tar.gz: read %q: %w", archivePath, nextErr)
		}
		entries++
		if entries > maxArchiveEntries {
			return fmt.Errorf("extract tar.gz: archive exceeds %d entries", maxArchiveEntries)
		}
		cleanName, pathErr := validateArchivePath(header.Name, packageDir)
		if pathErr != nil {
			return fmt.Errorf("extract tar.gz entry %q: %w", header.Name, pathErr)
		}
		if _, exists := seen[cleanName]; exists {
			return fmt.Errorf("extract tar.gz entry %q: duplicate canonical path %q", header.Name, cleanName)
		}
		seen[cleanName] = struct{}{}
		target := filepath.Join(destination, filepath.FromSlash(cleanName))
		switch header.Typeflag {
		case tar.TypeDir:
			if mkdirErr := os.MkdirAll(target, 0o700); mkdirErr != nil {
				return fmt.Errorf("extract tar.gz: create directory %q: %w", target, mkdirErr)
			}
		case tar.TypeReg, tar.TypeRegA:
			if cleanName == packageDir {
				return fmt.Errorf("extract tar.gz entry %q: package root must be a directory", header.Name)
			}
			if header.Size < 0 || header.Size > maxUncompressedBytes-total {
				return fmt.Errorf("extract tar.gz: uncompressed data exceeds %d bytes", maxUncompressedBytes)
			}
			if writeErr := writeTarFile(tarReader, target, header.Size); writeErr != nil {
				return fmt.Errorf("extract tar.gz entry %q: %w", header.Name, writeErr)
			}
			total += header.Size
		default:
			return fmt.Errorf("extract tar.gz entry %q: unsupported type %d", header.Name, header.Typeflag)
		}
	}
	if _, err := io.Copy(io.Discard, gzipReader); err != nil {
		return fmt.Errorf("extract tar.gz: validate gzip stream %q: %w", archivePath, err)
	}
	return nil
}

func writeTarFile(reader io.Reader, target string, size int64) (err error) {
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return fmt.Errorf("create parent directory %q: %w", filepath.Dir(target), err)
	}
	file, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("create file %q: %w", target, err)
	}
	defer func() {
		err = errors.Join(err, wrapCloseError("close file", target, file.Close()))
	}()
	written, err := io.Copy(file, reader)
	if err != nil {
		return fmt.Errorf("write file %q: %w", target, err)
	}
	if written != size {
		return fmt.Errorf("write file %q: wrote %d bytes, expected %d", target, written, size)
	}
	return nil
}

func extractZip(archivePath string, destination string, packageDir string) (err error) {
	archiveFile, err := openArchiveFile(archivePath)
	if err != nil {
		return fmt.Errorf("extract zip: open %q: %w", archivePath, err)
	}
	defer func() {
		err = errors.Join(err, wrapCloseError("close archive", archivePath, archiveFile.Close()))
	}()
	info, err := archiveFile.Stat()
	if err != nil {
		return fmt.Errorf("extract zip: stat %q: %w", archivePath, err)
	}
	archive, err := zip.NewReader(archiveFile, info.Size())
	if err != nil {
		return fmt.Errorf("extract zip: read %q: %w", archivePath, err)
	}
	if len(archive.File) > maxArchiveEntries {
		return fmt.Errorf("extract zip: archive exceeds %d entries", maxArchiveEntries)
	}
	type zipEntry struct {
		file      *zip.File
		cleanName string
	}
	entries := make([]zipEntry, 0, len(archive.File))
	seen := make(map[string]struct{})
	var declaredTotal int64
	for _, file := range archive.File {
		cleanName, pathErr := validateArchivePath(file.Name, packageDir)
		if pathErr != nil {
			return fmt.Errorf("extract zip entry %q: %w", file.Name, pathErr)
		}
		if _, exists := seen[cleanName]; exists {
			return fmt.Errorf("extract zip entry %q: duplicate canonical path %q", file.Name, cleanName)
		}
		seen[cleanName] = struct{}{}
		mode := file.Mode()
		if mode&os.ModeSymlink != 0 || (!mode.IsRegular() && !mode.IsDir()) {
			return fmt.Errorf("extract zip entry %q: unsupported mode %v", file.Name, mode)
		}
		if cleanName == packageDir && !mode.IsDir() {
			return fmt.Errorf("extract zip entry %q: package root must be a directory", file.Name)
		}
		if mode.IsRegular() {
			if file.UncompressedSize64 > math.MaxInt64 || int64(file.UncompressedSize64) > maxUncompressedBytes-declaredTotal {
				return fmt.Errorf("extract zip: uncompressed data exceeds %d bytes", maxUncompressedBytes)
			}
			declaredTotal += int64(file.UncompressedSize64)
		}
		entries = append(entries, zipEntry{file: file, cleanName: cleanName})
	}

	var actualTotal int64
	for _, entry := range entries {
		target := filepath.Join(destination, filepath.FromSlash(entry.cleanName))
		if entry.file.Mode().IsDir() {
			if err := os.MkdirAll(target, 0o700); err != nil {
				return fmt.Errorf("extract zip: create directory %q: %w", target, err)
			}
			continue
		}
		written, writeErr := writeZipFile(entry.file, target, maxUncompressedBytes-actualTotal)
		if writeErr != nil {
			return fmt.Errorf("extract zip entry %q: %w", entry.file.Name, writeErr)
		}
		actualTotal += written
	}
	return nil
}

func writeZipFile(entry *zip.File, target string, remaining int64) (written int64, err error) {
	reader, err := entry.Open()
	if err != nil {
		return 0, fmt.Errorf("open compressed file: %w", err)
	}
	defer func() {
		err = errors.Join(err, wrapCloseError("close compressed file", entry.Name, reader.Close()))
	}()
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return 0, fmt.Errorf("create parent directory %q: %w", filepath.Dir(target), err)
	}
	file, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return 0, fmt.Errorf("create file %q: %w", target, err)
	}
	defer func() {
		err = errors.Join(err, wrapCloseError("close file", target, file.Close()))
	}()
	written, err = io.Copy(file, io.LimitReader(reader, remaining+1))
	if err != nil {
		return 0, fmt.Errorf("write file %q: %w", target, err)
	}
	if written > remaining {
		return 0, fmt.Errorf("uncompressed data exceeds %d bytes", maxUncompressedBytes)
	}
	if uint64(written) != entry.UncompressedSize64 {
		return 0, fmt.Errorf("wrote %d bytes, expected %d", written, entry.UncompressedSize64)
	}
	return written, nil
}

func wrapCloseError(operation string, name string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s %q: %w", operation, name, err)
}

func validateArchivePath(name string, packageDir string) (string, error) {
	normalized := strings.ReplaceAll(name, `\`, "/")
	if normalized == "" || strings.Contains(normalized, ":") || path.IsAbs(normalized) || hasVolumeName(normalized) {
		return "", fmt.Errorf("unsafe archive path")
	}
	cleanName := path.Clean(normalized)
	if cleanName == "." || cleanName == ".." || strings.HasPrefix(cleanName, "../") || path.IsAbs(cleanName) || hasVolumeName(cleanName) {
		return "", fmt.Errorf("unsafe archive path")
	}
	if cleanName != packageDir && !strings.HasPrefix(cleanName, packageDir+"/") {
		return "", fmt.Errorf("path is outside package directory %q", packageDir)
	}
	return cleanName, nil
}

func hasVolumeName(name string) bool {
	if filepath.VolumeName(name) != "" {
		return true
	}
	return len(name) >= 2 && ((name[0] >= 'a' && name[0] <= 'z') || (name[0] >= 'A' && name[0] <= 'Z')) && name[1] == ':'
}

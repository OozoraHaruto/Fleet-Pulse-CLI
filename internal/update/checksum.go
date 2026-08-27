package update

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

func VerifyChecksum(archivePath string, checksumPath string, expectedArchiveName string) error {
	if expectedArchiveName == "" || filepath.Base(expectedArchiveName) != expectedArchiveName || strings.ContainsAny(expectedArchiveName, `/\\`) {
		return fmt.Errorf("verify checksum: invalid expected archive name %q", expectedArchiveName)
	}
	checksumFile, err := os.Open(checksumPath)
	if err != nil {
		return fmt.Errorf("verify checksum: open %q: %w", checksumPath, err)
	}
	checksumBytes, readErr := io.ReadAll(io.LimitReader(checksumFile, 4097))
	closeErr := checksumFile.Close()
	if readErr != nil {
		return fmt.Errorf("verify checksum: read %q: %w", checksumPath, readErr)
	}
	if closeErr != nil {
		return fmt.Errorf("verify checksum: close %q: %w", checksumPath, closeErr)
	}
	if len(checksumBytes) > 4096 {
		return fmt.Errorf("verify checksum: %q exceeds 4096 bytes", checksumPath)
	}

	line := strings.TrimSuffix(string(checksumBytes), "\n")
	line = strings.TrimSuffix(line, "\r")
	if line == "" || strings.ContainsAny(line, "\r\n") {
		return fmt.Errorf("verify checksum: %q must contain exactly one nonempty line", checksumPath)
	}
	digestText, recordedName, found := strings.Cut(line, "  ")
	if !found || len(digestText) != sha256.Size*2 || recordedName != expectedArchiveName || strings.Contains(recordedName, "  ") {
		return fmt.Errorf("verify checksum: %q has invalid entry for %q", checksumPath, expectedArchiveName)
	}
	for _, character := range []byte(digestText) {
		if (character < '0' || character > '9') && (character < 'a' || character > 'f') {
			return fmt.Errorf("verify checksum: %q has invalid SHA-256 digest", checksumPath)
		}
	}
	expectedDigest, err := hex.DecodeString(digestText)
	if err != nil {
		return fmt.Errorf("verify checksum: decode digest in %q: %w", checksumPath, err)
	}

	archive, err := os.Open(archivePath)
	if err != nil {
		return fmt.Errorf("verify checksum: open %q: %w", archivePath, err)
	}
	hash := sha256.New()
	_, copyErr := io.Copy(hash, archive)
	closeErr = archive.Close()
	if copyErr != nil {
		return fmt.Errorf("verify checksum: read %q: %w", archivePath, copyErr)
	}
	if closeErr != nil {
		return fmt.Errorf("verify checksum: close %q: %w", archivePath, closeErr)
	}
	if subtle.ConstantTimeCompare(hash.Sum(nil), expectedDigest) != 1 {
		return fmt.Errorf("verify checksum: SHA-256 mismatch for %q", archivePath)
	}
	return nil
}

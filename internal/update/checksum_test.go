package update

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVerifyChecksum(t *testing.T) {
	const archiveName = "fleetpulse-v1.2.3-linux-amd64.tar.gz"
	const archiveContents = "verified archive bytes"
	digestBytes := sha256.Sum256([]byte(archiveContents))
	digest := hex.EncodeToString(digestBytes[:])

	tests := map[string]struct {
		archiveContents string
		checksum        string
		writeArchive    bool
		wantErr         bool
	}{
		"valid GNU line": {
			archiveContents: archiveContents,
			checksum:        digest + "  " + archiveName + "\n",
			writeArchive:    true,
		},
		"uppercase digest": {
			archiveContents: archiveContents,
			checksum:        strings.ToUpper(digest) + "  " + archiveName + "\n",
			writeArchive:    true,
			wantErr:         true,
		},
		"malformed hex": {
			archiveContents: archiveContents,
			checksum:        strings.Repeat("g", sha256.Size*2) + "  " + archiveName + "\n",
			writeArchive:    true,
			wantErr:         true,
		},
		"multiple entries": {
			archiveContents: archiveContents,
			checksum:        digest + "  " + archiveName + "\n" + digest + "  " + archiveName + "\n",
			writeArchive:    true,
			wantErr:         true,
		},
		"another archive": {
			archiveContents: archiveContents,
			checksum:        digest + "  another.tar.gz\n",
			writeArchive:    true,
			wantErr:         true,
		},
		"path separator": {
			archiveContents: archiveContents,
			checksum:        digest + "  directory/" + archiveName + "\n",
			writeArchive:    true,
			wantErr:         true,
		},
		"missing archive": {
			checksum: digest + "  " + archiveName + "\n",
			wantErr:  true,
		},
		"altered archive": {
			archiveContents: archiveContents + " altered",
			checksum:        digest + "  " + archiveName + "\n",
			writeArchive:    true,
			wantErr:         true,
		},
		"oversized checksum": {
			archiveContents: archiveContents,
			checksum:        strings.Repeat("a", 4097),
			writeArchive:    true,
			wantErr:         true,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			directory := t.TempDir()
			archivePath := filepath.Join(directory, archiveName)
			checksumPath := archivePath + ".sha256"
			if tc.writeArchive {
				if err := os.WriteFile(archivePath, []byte(tc.archiveContents), 0o600); err != nil {
					t.Fatalf("WriteFile(%q) error = %v", archivePath, err)
				}
			}
			if err := os.WriteFile(checksumPath, []byte(tc.checksum), 0o600); err != nil {
				t.Fatalf("WriteFile(%q) error = %v", checksumPath, err)
			}

			err := VerifyChecksum(archivePath, checksumPath, archiveName)
			if (err != nil) != tc.wantErr {
				t.Fatalf("VerifyChecksum(%q, %q, %q) error = %v, wantErr %v", archivePath, checksumPath, archiveName, err, tc.wantErr)
			}
		})
	}
}

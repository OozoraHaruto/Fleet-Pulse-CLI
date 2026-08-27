package update

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

const testMaxUncompressedBytes = int64(512 << 20)

type testArchiveEntry struct {
	name         string
	body         string
	mode         fs.FileMode
	tarType      byte
	linkName     string
	declaredSize int64
}

func TestExtractPackageTarGz(t *testing.T) {
	artifact := Artifact{
		ArchiveName:   "fleetpulse-v1.2.3-linux-amd64.tar.gz",
		PackageDir:    "fleetpulse-v1.2.3-linux-amd64",
		BinaryName:    "fleetpulse",
		HelperName:    "update-helper.sh",
		InstallerName: "install.sh",
		TargetOS:      "linux",
	}
	testValidExtraction(t, artifact, writeTestTarGz)
}

func TestExtractPackageZip(t *testing.T) {
	artifact := Artifact{
		ArchiveName:   "fleetpulse-v1.2.3-windows-amd64.zip",
		PackageDir:    "fleetpulse-v1.2.3-windows-amd64",
		BinaryName:    "fleetpulse.exe",
		HelperName:    "update-helper.ps1",
		InstallerName: "install.ps1",
		TargetOS:      "windows",
	}
	testValidExtraction(t, artifact, writeTestZip)
}

func TestExtractPackageRejectsMaliciousArchives(t *testing.T) {
	baseArtifact := Artifact{
		PackageDir:    "package",
		BinaryName:    "fleetpulse",
		HelperName:    "update-helper.sh",
		InstallerName: "install.sh",
		TargetOS:      "linux",
	}
	valid := []testArchiveEntry{
		{name: "package/fleetpulse", body: "binary", mode: 0o755},
		{name: "package/update-helper.sh", body: "helper", mode: 0o755},
		{name: "package/install.sh", body: "installer", mode: 0o755},
	}
	manyEntries := append([]testArchiveEntry{}, valid...)
	manyDirectories := append([]testArchiveEntry{}, valid...)
	for index := 0; index < 126; index++ {
		manyEntries = append(manyEntries, testArchiveEntry{name: "package/file-" + strconv.Itoa(index), body: "x", mode: 0o600})
		manyDirectories = append(manyDirectories, testArchiveEntry{name: "package/directory-" + strconv.Itoa(index) + "/", mode: os.ModeDir | 0o700, tarType: tar.TypeDir})
	}
	tests := map[string]struct {
		archiveName string
		write       func(*testing.T, string, []testArchiveEntry)
		entries     []testArchiveEntry
	}{
		"tar parent traversal": {
			archiveName: "package.tar.gz",
			write:       writeTestTarGz,
			entries:     appendEntries(valid, testArchiveEntry{name: "../outside", body: "outside"}),
		},
		"zip rooted parent traversal": {
			archiveName: "package.zip",
			write:       writeTestZip,
			entries:     appendEntries(valid, testArchiveEntry{name: "/package/../../outside", body: "outside"}),
		},
		"tar absolute path": {
			archiveName: "package.tar.gz",
			write:       writeTestTarGz,
			entries:     appendEntries(valid, testArchiveEntry{name: "/absolute/path", body: "outside"}),
		},
		"zip Windows absolute path": {
			archiveName: "package.zip",
			write:       writeTestZip,
			entries:     appendEntries(valid, testArchiveEntry{name: `C:\absolute\path`, body: "outside"}),
		},
		"tar backslash traversal": {
			archiveName: "package.tar.gz",
			write:       writeTestTarGz,
			entries:     appendEntries(valid, testArchiveEntry{name: `package\..\outside`, body: "outside"}),
		},
		"tar ADS colon": {
			archiveName: "package.tar.gz",
			write:       writeTestTarGz,
			entries:     appendEntries(valid, testArchiveEntry{name: "package/fleetpulse:payload", body: "outside"}),
		},
		"zip component colon": {
			archiveName: "package.zip",
			write:       writeTestZip,
			entries:     appendEntries(valid, testArchiveEntry{name: "package/sub:stream/file", body: "outside"}),
		},
		"tar symlink to outside": {
			archiveName: "package.tar.gz",
			write:       writeTestTarGz,
			entries:     appendEntries(valid, testArchiveEntry{name: "package/symlink-to-outside", tarType: tar.TypeSymlink, linkName: "../outside", mode: os.ModeSymlink | 0o777}),
		},
		"tar hard link": {
			archiveName: "package.tar.gz",
			write:       writeTestTarGz,
			entries:     appendEntries(valid, testArchiveEntry{name: "package/hardlink", tarType: tar.TypeLink, linkName: "package/fleetpulse"}),
		},
		"zip symlink to outside": {
			archiveName: "package.zip",
			write:       writeTestZip,
			entries:     appendEntries(valid, testArchiveEntry{name: "package/symlink-to-outside", body: "../outside", mode: os.ModeSymlink | 0o777}),
		},
		"tar device entry": {
			archiveName: "package.tar.gz",
			write:       writeTestTarGz,
			entries:     appendEntries(valid, testArchiveEntry{name: "package/device-entry", tarType: tar.TypeChar, mode: os.ModeDevice | os.ModeCharDevice | 0o600}),
		},
		"wrong top level": {
			archiveName: "package.zip",
			write:       writeTestZip,
			entries:     appendEntries(valid, testArchiveEntry{name: "wrong-top-level/fleetpulse", body: "outside"}),
		},
		"package without expected binary": {
			archiveName: "package.tar.gz",
			write:       writeTestTarGz,
			entries:     valid[1:],
		},
		"package without update helper": {
			archiveName: "package.zip",
			write:       writeTestZip,
			entries:     []testArchiveEntry{valid[0], valid[2]},
		},
		"package without installer": {
			archiveName: "package.tar.gz",
			write:       writeTestTarGz,
			entries:     valid[:2],
		},
		"tar uncompressed payload above 512 MiB": {
			archiveName: "package.tar.gz",
			write:       writeTestTarGz,
			entries:     appendEntries(valid, testArchiveEntry{name: "package/large", declaredSize: testMaxUncompressedBytes + 1}),
		},
		"zip uncompressed payload above 512 MiB": {
			archiveName: "package.zip",
			write:       writeTestZip,
			entries:     appendEntries(valid, testArchiveEntry{name: "package/large", declaredSize: testMaxUncompressedBytes + 1}),
		},
		"tar more than 128 archive entries": {
			archiveName: "package.tar.gz",
			write:       writeTestTarGz,
			entries:     manyEntries,
		},
		"zip more than 128 archive entries": {
			archiveName: "package.zip",
			write:       writeTestZip,
			entries:     manyEntries,
		},
		"tar more than 128 directory entries": {
			archiveName: "package.tar.gz",
			write:       writeTestTarGz,
			entries:     manyDirectories,
		},
		"zip more than 128 directory entries": {
			archiveName: "package.zip",
			write:       writeTestZip,
			entries:     manyDirectories,
		},
		"tar duplicate canonical directory": {
			archiveName: "package.tar.gz",
			write:       writeTestTarGz,
			entries: appendEntries(valid,
				testArchiveEntry{name: "package/a/", mode: os.ModeDir | 0o700, tarType: tar.TypeDir},
				testArchiveEntry{name: "package/x/../a/", mode: os.ModeDir | 0o700, tarType: tar.TypeDir}),
		},
		"zip duplicate directory": {
			archiveName: "package.zip",
			write:       writeTestZip,
			entries: appendEntries(valid,
				testArchiveEntry{name: "package/a/", mode: os.ModeDir | 0o700},
				testArchiveEntry{name: "package/a/", mode: os.ModeDir | 0o700}),
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			parent := t.TempDir()
			archivePath := filepath.Join(parent, tc.archiveName)
			destination := filepath.Join(parent, "destination")
			outsidePath := filepath.Join(parent, "outside")
			artifact := baseArtifact
			artifact.ArchiveName = tc.archiveName
			tc.write(t, archivePath, tc.entries)
			if err := os.MkdirAll(filepath.Join(destination, artifact.PackageDir), 0o700); err != nil {
				t.Fatalf("MkdirAll(%q) error = %v", destination, err)
			}
			staleHelper := filepath.Join(destination, artifact.PackageDir, artifact.HelperName)
			if err := os.WriteFile(staleHelper, []byte("stale"), 0o700); err != nil {
				t.Fatalf("WriteFile(%q) error = %v", staleHelper, err)
			}

			_, err := ExtractPackage(archivePath, destination, artifact)
			if err == nil {
				t.Fatalf("ExtractPackage(%q, %q, %#v) error = nil, want error", archivePath, destination, artifact)
			}
			if _, statErr := os.Stat(destination); !os.IsNotExist(statErr) {
				t.Errorf("Stat(%q) error = %v, want not exist", destination, statErr)
			}
			if _, statErr := os.Stat(outsidePath); !os.IsNotExist(statErr) {
				t.Errorf("Stat(%q) error = %v, want not exist", outsidePath, statErr)
			}
		})
	}
}

func TestExtractPackageRejectsCorruptedGzipTrailer(t *testing.T) {
	parent := t.TempDir()
	archivePath := filepath.Join(parent, "package.tar.gz")
	destination := filepath.Join(parent, "destination")
	artifact := Artifact{ArchiveName: "package.tar.gz", PackageDir: "package", BinaryName: "fleetpulse", HelperName: "update-helper.sh", InstallerName: "install.sh", TargetOS: "linux"}
	entries := []testArchiveEntry{
		{name: "package/fleetpulse", body: "binary", mode: 0o700},
		{name: "package/update-helper.sh", body: "helper", mode: 0o700},
		{name: "package/install.sh", body: "installer", mode: 0o700},
	}
	writeTestTarGz(t, archivePath, entries)
	contents, err := os.ReadFile(archivePath)
	if err != nil {
		t.Fatalf("ReadFile(%q) error = %v", archivePath, err)
	}
	contents[len(contents)-1] ^= 0xff
	if err := os.WriteFile(archivePath, contents, 0o600); err != nil {
		t.Fatalf("WriteFile(%q) error = %v", archivePath, err)
	}

	if _, err := ExtractPackage(archivePath, destination, artifact); err == nil {
		t.Fatalf("ExtractPackage(%q, %q, %#v) error = nil, want error", archivePath, destination, artifact)
	}
	if _, err := os.Stat(destination); !os.IsNotExist(err) {
		t.Errorf("Stat(%q) error = %v, want not exist", destination, err)
	}
}

func TestExtractPackageUsesArtifactTargetForModes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix permission bits are unavailable")
	}
	tests := map[string]struct {
		artifact Artifact
		write    func(*testing.T, string, []testArchiveEntry)
		wantMode fs.FileMode
	}{
		"Windows artifact remains private": {
			artifact: Artifact{ArchiveName: "package.zip", PackageDir: "package", BinaryName: "fleetpulse.exe", HelperName: "update-helper.ps1", InstallerName: "install.ps1", TargetOS: "windows"},
			write:    writeTestZip,
			wantMode: 0o600,
		},
		"Unix artifact becomes executable": {
			artifact: Artifact{ArchiveName: "package.tar.gz", PackageDir: "package", BinaryName: "fleetpulse", HelperName: "update-helper.sh", InstallerName: "install.sh", TargetOS: "linux"},
			write:    writeTestTarGz,
			wantMode: 0o755,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			parent := t.TempDir()
			archivePath := filepath.Join(parent, tc.artifact.ArchiveName)
			destination := filepath.Join(parent, "destination")
			entries := []testArchiveEntry{
				{name: "package/" + tc.artifact.BinaryName, body: "binary", mode: 0o777},
				{name: "package/" + tc.artifact.HelperName, body: "helper", mode: 0o777},
				{name: "package/" + tc.artifact.InstallerName, body: "installer", mode: 0o777},
			}
			tc.write(t, archivePath, entries)
			staged, err := ExtractPackage(archivePath, destination, tc.artifact)
			if err != nil {
				t.Fatalf("ExtractPackage(%q, %q, %#v) error = %v", archivePath, destination, tc.artifact, err)
			}
			for _, stagedPath := range []string{staged.BinaryPath, staged.HelperPath, staged.InstallerPath} {
				info, err := os.Stat(stagedPath)
				if err != nil {
					t.Fatalf("Stat(%q) error = %v", stagedPath, err)
				}
				if info.Mode().Perm() != tc.wantMode {
					t.Errorf("Stat(%q) mode = %v, want %v", stagedPath, info.Mode().Perm(), tc.wantMode)
				}
			}
		})
	}
}

func TestExtractPackagePropagatesArchiveCloseError(t *testing.T) {
	parent := t.TempDir()
	archivePath := filepath.Join(parent, "package.zip")
	destination := filepath.Join(parent, "destination")
	artifact := Artifact{ArchiveName: "package.zip", PackageDir: "package", BinaryName: "fleetpulse.exe", HelperName: "update-helper.ps1", InstallerName: "install.ps1", TargetOS: "windows"}
	entries := []testArchiveEntry{
		{name: "package/fleetpulse.exe", body: "binary", mode: 0o600},
		{name: "package/update-helper.ps1", body: "helper", mode: 0o600},
		{name: "package/install.ps1", body: "installer", mode: 0o600},
	}
	writeTestZip(t, archivePath, entries)
	originalOpen := openArchiveFile
	openArchiveFile = func(name string) (archiveFile, error) {
		file, err := os.Open(name)
		if err != nil {
			return nil, err
		}
		return &closeErrorArchiveFile{File: file}, nil
	}
	t.Cleanup(func() { openArchiveFile = originalOpen })

	if _, err := ExtractPackage(archivePath, destination, artifact); !errors.Is(err, errTestClose) {
		t.Fatalf("ExtractPackage(%q, %q, %#v) error = %v, want %v", archivePath, destination, artifact, err, errTestClose)
	}
	if _, err := os.Stat(destination); !os.IsNotExist(err) {
		t.Errorf("Stat(%q) error = %v, want not exist", destination, err)
	}
}

var errTestClose = errors.New("test archive close error")

type closeErrorArchiveFile struct {
	*os.File
}

func (file *closeErrorArchiveFile) Close() error {
	return errors.Join(file.File.Close(), errTestClose)
}

func TestExtractPackageAllows128RegularFiles(t *testing.T) {
	artifact := Artifact{PackageDir: "package", BinaryName: "fleetpulse", HelperName: "update-helper.sh", InstallerName: "install.sh", TargetOS: "linux"}
	entries := []testArchiveEntry{
		{name: "package/", mode: os.ModeDir | 0o700, tarType: tar.TypeDir},
		{name: "package/fleetpulse", body: "binary", mode: 0o700},
		{name: "package/update-helper.sh", body: "helper", mode: 0o700},
		{name: "package/install.sh", body: "installer", mode: 0o700},
	}
	for index := 0; index < 124; index++ {
		entries = append(entries, testArchiveEntry{name: "package/file-" + strconv.Itoa(index), body: "x", mode: 0o600})
	}
	tests := map[string]struct {
		archiveName string
		write       func(*testing.T, string, []testArchiveEntry)
	}{
		"tar.gz": {archiveName: "package.tar.gz", write: writeTestTarGz},
		"zip":    {archiveName: "package.zip", write: writeTestZip},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			parent := t.TempDir()
			archivePath := filepath.Join(parent, tc.archiveName)
			destination := filepath.Join(parent, "destination")
			artifact.ArchiveName = tc.archiveName
			tc.write(t, archivePath, entries)
			if _, err := ExtractPackage(archivePath, destination, artifact); err != nil {
				t.Fatalf("ExtractPackage(%q, %q, %#v) error = %v", archivePath, destination, artifact, err)
			}
		})
	}
}

func TestExtractPackageRemovesDestinationOnArchiveError(t *testing.T) {
	parent := t.TempDir()
	destination := filepath.Join(parent, "destination")
	if err := os.MkdirAll(destination, 0o700); err != nil {
		t.Fatalf("MkdirAll(%q) error = %v", destination, err)
	}
	artifact := Artifact{ArchiveName: "package.tar.gz", PackageDir: "package", BinaryName: "fleetpulse", HelperName: "update-helper.sh", InstallerName: "install.sh", TargetOS: "linux"}

	_, err := ExtractPackage(filepath.Join(parent, "missing.tar.gz"), destination, artifact)
	if err == nil {
		t.Fatal("ExtractPackage missing archive error = nil, want error")
	}
	if _, statErr := os.Stat(destination); !os.IsNotExist(statErr) {
		t.Errorf("Stat(%q) error = %v, want not exist", destination, statErr)
	}
}

func testValidExtraction(t *testing.T, artifact Artifact, writeArchive func(*testing.T, string, []testArchiveEntry)) {
	t.Helper()
	parent := t.TempDir()
	archivePath := filepath.Join(parent, artifact.ArchiveName)
	destination := filepath.Join(parent, "destination")
	entries := []testArchiveEntry{
		{name: artifact.PackageDir + "/", mode: os.ModeDir | 0o755, tarType: tar.TypeDir},
		{name: filepath.ToSlash(filepath.Join(artifact.PackageDir, artifact.BinaryName)), body: "binary", mode: 0o700},
		{name: filepath.ToSlash(filepath.Join(artifact.PackageDir, artifact.HelperName)), body: "helper", mode: 0o700},
		{name: filepath.ToSlash(filepath.Join(artifact.PackageDir, artifact.InstallerName)), body: "installer", mode: 0o700},
	}
	writeArchive(t, archivePath, entries)

	got, err := ExtractPackage(archivePath, destination, artifact)
	if err != nil {
		t.Fatalf("ExtractPackage(%q, %q, %#v) error = %v", archivePath, destination, artifact, err)
	}
	wantRoot := filepath.Join(destination, artifact.PackageDir)
	if got.Root != wantRoot {
		t.Errorf("ExtractPackage Root = %q, want %q", got.Root, wantRoot)
	}
	paths := map[string]struct {
		got     string
		want    string
		content string
	}{
		"binary":    {got: got.BinaryPath, want: filepath.Join(wantRoot, artifact.BinaryName), content: "binary"},
		"helper":    {got: got.HelperPath, want: filepath.Join(wantRoot, artifact.HelperName), content: "helper"},
		"installer": {got: got.InstallerPath, want: filepath.Join(wantRoot, artifact.InstallerName), content: "installer"},
	}
	for name, staged := range paths {
		t.Run(name, func(t *testing.T) {
			if staged.got != staged.want {
				t.Errorf("staged path = %q, want %q", staged.got, staged.want)
			}
			assertPathUnder(t, destination, staged.got)
			contents, readErr := os.ReadFile(staged.got)
			if readErr != nil {
				t.Fatalf("ReadFile(%q) error = %v", staged.got, readErr)
			}
			if string(contents) != staged.content {
				t.Errorf("ReadFile(%q) = %q, want %q", staged.got, contents, staged.content)
			}
			info, statErr := os.Stat(staged.got)
			if statErr != nil {
				t.Fatalf("Stat(%q) error = %v", staged.got, statErr)
			}
			if !info.Mode().IsRegular() {
				t.Errorf("Stat(%q) mode = %v, want regular", staged.got, info.Mode())
			}
			if artifact.TargetOS == "windows" && info.Mode().Perm() != 0o600 {
				t.Errorf("Stat(%q) mode = %v, want 0600 for Windows artifact", staged.got, info.Mode())
			}
			if artifact.TargetOS != "windows" && info.Mode().Perm()&0o500 != 0o500 {
				t.Errorf("Stat(%q) mode = %v, want at least 0500 for Unix artifact", staged.got, info.Mode())
			}
		})
	}
}

func assertPathUnder(t *testing.T, root string, candidate string) {
	t.Helper()
	relative, err := filepath.Rel(root, candidate)
	if err != nil {
		t.Fatalf("Rel(%q, %q) error = %v", root, candidate, err)
	}
	if relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) || filepath.IsAbs(relative) {
		t.Errorf("path %q is outside %q", candidate, root)
	}
}

func appendEntries(entries []testArchiveEntry, extra ...testArchiveEntry) []testArchiveEntry {
	result := append([]testArchiveEntry{}, entries...)
	return append(result, extra...)
}

func writeTestTarGz(t *testing.T, archivePath string, entries []testArchiveEntry) {
	t.Helper()
	archive, err := os.Create(archivePath)
	if err != nil {
		t.Fatalf("Create(%q) error = %v", archivePath, err)
	}
	gzipWriter := gzip.NewWriter(archive)
	tarWriter := tar.NewWriter(gzipWriter)
	incomplete := false
	for _, entry := range entries {
		typeFlag := entry.tarType
		if typeFlag == 0 {
			typeFlag = tar.TypeReg
		}
		size := int64(len(entry.body))
		if entry.declaredSize > 0 {
			size = entry.declaredSize
		}
		header := &tar.Header{Name: entry.name, Mode: int64(entry.mode.Perm()), Size: size, Typeflag: typeFlag, Linkname: entry.linkName}
		if err := tarWriter.WriteHeader(header); err != nil {
			t.Fatalf("WriteHeader(%q) error = %v", entry.name, err)
		}
		if entry.declaredSize > int64(len(entry.body)) {
			incomplete = true
			break
		}
		if entry.body != "" {
			if _, err := tarWriter.Write([]byte(entry.body)); err != nil {
				t.Fatalf("Write(%q) error = %v", entry.name, err)
			}
		}
	}
	if !incomplete {
		if err := tarWriter.Close(); err != nil {
			t.Fatalf("tar Close(%q) error = %v", archivePath, err)
		}
	}
	if err := gzipWriter.Close(); err != nil {
		t.Fatalf("gzip Close(%q) error = %v", archivePath, err)
	}
	if err := archive.Close(); err != nil {
		t.Fatalf("Close(%q) error = %v", archivePath, err)
	}
}

func writeTestZip(t *testing.T, archivePath string, entries []testArchiveEntry) {
	t.Helper()
	archive, err := os.Create(archivePath)
	if err != nil {
		t.Fatalf("Create(%q) error = %v", archivePath, err)
	}
	zipWriter := zip.NewWriter(archive)
	for _, entry := range entries {
		header := &zip.FileHeader{Name: entry.name, Method: zip.Store}
		header.SetMode(entry.mode)
		var writer interface{ Write([]byte) (int, error) }
		if entry.declaredSize > int64(len(entry.body)) {
			header.UncompressedSize64 = uint64(entry.declaredSize)
			header.CompressedSize64 = uint64(len(entry.body))
			writer, err = zipWriter.CreateRaw(header)
		} else {
			writer, err = zipWriter.CreateHeader(header)
		}
		if err != nil {
			t.Fatalf("CreateHeader(%q) error = %v", entry.name, err)
		}
		if entry.body != "" {
			if _, err := writer.Write([]byte(entry.body)); err != nil {
				t.Fatalf("Write(%q) error = %v", entry.name, err)
			}
		}
	}
	if err := zipWriter.Close(); err != nil {
		t.Fatalf("zip Close(%q) error = %v", archivePath, err)
	}
	if err := archive.Close(); err != nil {
		t.Fatalf("Close(%q) error = %v", archivePath, err)
	}
}

package update

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestWindowsDACLACEPolicy(t *testing.T) {
	tests := map[string]struct {
		aceType uint8
		flags   uint8
		mask    uint32
		trusted bool
		wantErr bool
	}{
		"untrusted read grant":                 {aceType: 0, mask: 0x00000001},
		"untrusted inherited write grant":      {aceType: 0, flags: 0x10, mask: 0x00000002, wantErr: true},
		"untrusted inherit-only child grant":   {aceType: 0, flags: 0x08, mask: 0x00000004, wantErr: true},
		"untrusted delete-child grant":         {aceType: 0, mask: 0x00000040, wantErr: true},
		"untrusted generic-write grant":        {aceType: 0, mask: 0x40000000, wantErr: true},
		"untrusted generic-all grant":          {aceType: 0, mask: 0x10000000, wantErr: true},
		"untrusted maximum-allowed grant":      {aceType: 0, mask: 0x02000000, wantErr: true},
		"trusted generic-all grant":            {aceType: 0, mask: 0x10000000, trusted: true},
		"deny ACE":                             {aceType: 1, mask: 0x10000000},
		"allowed object ACE rejected":          {aceType: 5, mask: 0x00000001, wantErr: true},
		"trusted object ACE rejected":          {aceType: 5, mask: 0x00000001, trusted: true, wantErr: true},
		"denied object ACE rejected":           {aceType: 6, mask: 0x00000001, wantErr: true},
		"allowed callback ACE rejected":        {aceType: 9, mask: 0x00000001, wantErr: true},
		"denied callback ACE rejected":         {aceType: 10, mask: 0x00000001, wantErr: true},
		"allowed callback object ACE rejected": {aceType: 11, mask: 0x00000001, wantErr: true},
		"denied callback object ACE rejected":  {aceType: 12, mask: 0x00000001, wantErr: true},
		"unknown ACE rejected":                 {aceType: 42, mask: 0x00000001, wantErr: true},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			ace, err := parseWindowsDACLACE(makeWindowsDACLACE(tc.aceType, tc.flags, tc.mask))
			if err == nil {
				err = validateWindowsDACLACE(ace, tc.trusted)
			}
			if (err != nil) != tc.wantErr {
				t.Fatalf("Windows DACL ACE policy error = %v, wantErr %v", err, tc.wantErr)
			}
		})
	}
}

func TestWindowsManifestParentDACLPolicy(t *testing.T) {
	inheritedWrite := windowsDACLACE{aceType: windowsAccessAllowedACEType, flags: 0x10, mask: 0x00000002}
	if err := validateWindowsManifestParentDACL([]windowsDACLACE{inheritedWrite}, []bool{false}); err == nil {
		t.Fatal("validateWindowsManifestParentDACL() error = nil, want inherited untrusted write rejection")
	}
	if err := validateWindowsManifestParentDACL([]windowsDACLACE{inheritedWrite}, []bool{true}); err != nil {
		t.Fatalf("validateWindowsManifestParentDACL() error = %v, want trusted inherited write accepted", err)
	}
}

func TestParseWindowsDACLACERejectsMalformedRecord(t *testing.T) {
	for name, record := range map[string][]byte{
		"short header":       {0, 0, 8},
		"truncated ACE":      {0, 0, 20, 0, 1, 0, 0, 0},
		"undersized allow":   {0, 0, 8, 0, 1, 0, 0, 0},
		"trailing ACE bytes": append(makeWindowsDACLACE(0, 0, 1), 0),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := parseWindowsDACLACE(record); err == nil {
				t.Fatal("parseWindowsDACLACE() error = nil, want malformed record error")
			}
		})
	}
}

func makeWindowsDACLACE(aceType uint8, flags uint8, mask uint32) []byte {
	record := make([]byte, 20)
	record[0] = aceType
	record[1] = flags
	record[2] = byte(len(record))
	record[3] = byte(len(record) >> 8)
	record[4] = byte(mask)
	record[5] = byte(mask >> 8)
	record[6] = byte(mask >> 16)
	record[7] = byte(mask >> 24)
	return record
}

func TestWriteManifest(t *testing.T) {
	directory := t.TempDir()
	manifestPath := filepath.Join(directory, "apply.manifest")
	manifest := validManifestIn(t, directory, "linux")
	t.Setenv("GITHUB_TOKEN", "secret-test-token")

	if err := WriteManifest(manifestPath, manifest); err != nil {
		t.Fatalf("WriteManifest(%q) error = %v", manifestPath, err)
	}
	contents, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatalf("ReadFile(%q) error = %v", manifestPath, err)
	}
	want := "format\t1\n" +
		"parent_pid\t1234\n" +
		"version\tv1.2.3\n" +
		"source\t" + manifest.SourcePath + "\n" +
		"target\t/usr/local/bin/fleetpulse\n" +
		"backup\t/usr/local/bin/fleetpulse.old\n" +
		"mode\tservice\n" +
		"service\tfleetpulse.service\n" +
		"installer\t" + manifest.InstallerPath + "\n" +
		"result\t" + manifest.ResultPath + "\n" +
		"temp_root\t" + manifest.TempRoot + "\n"
	if string(contents) != want {
		t.Errorf("WriteManifest() contents = %q, want %q", contents, want)
	}
	if bytes.Contains(contents, []byte("secret-test-token")) {
		t.Errorf("WriteManifest() contents include GITHUB_TOKEN: %q", contents)
	}
	info, err := os.Stat(manifestPath)
	if err != nil {
		t.Fatalf("Stat(%q) error = %v", manifestPath, err)
	}
	if permission := info.Mode().Perm(); permission != 0o600 {
		t.Errorf("WriteManifest() mode = %04o, want 0600", permission)
	}
}

func TestWriteManifestRejectsTargetOSMismatch(t *testing.T) {
	manifest := validManifestIn(t, t.TempDir(), "linux")
	manifest.TargetOS = differentTargetOS()
	manifest.Mode = ModeStandalone
	manifest.ServiceName = ""
	if err := WriteManifest(filepath.Join(manifest.TempRoot, "apply.manifest"), manifest); err == nil {
		t.Fatal("WriteManifest() error = nil, want target OS mismatch error")
	}
}

func TestWriteManifestDerivesServiceFromRuntime(t *testing.T) {
	root := t.TempDir()
	manifest := validManifestIn(t, root, runtime.GOOS)
	manifest.Mode = ModeService
	manifest.ServiceName = serviceForTarget(differentTargetOS())
	if err := WriteManifest(filepath.Join(root, "apply.manifest"), manifest); err == nil {
		t.Fatal("WriteManifest() error = nil, want runtime service identity error")
	}
}

func TestValidateManifestAcceptsWindowsTargetPaths(t *testing.T) {
	tests := map[string]ApplyManifest{
		"drive paths with case-insensitive containment": {
			TargetOS: "windows", ParentPID: 1234, Version: "v1.2.3", SourcePath: `c:\STAGE\fleetpulse.exe`,
			TargetPath: `C:\Program Files\FleetPulse\fleetpulse.exe`, BackupPath: `C:\Program Files\FleetPulse\fleetpulse.exe.old`,
			Mode: ModeStandalone, InstallerPath: `C:\Stage\install.ps1`, ResultPath: `C:\stage\update-result.txt`, TempRoot: `C:\Stage`,
		},
		"UNC paths": {
			TargetOS: "windows", ParentPID: 1234, Version: "v1.2.3", SourcePath: `\\server\share\stage\fleetpulse.exe`,
			TargetPath: `\\server\share\FleetPulse\fleetpulse.exe`, BackupPath: `\\server\share\FleetPulse\fleetpulse.exe.old`,
			Mode: ModeStandalone, InstallerPath: `\\server\share\stage\install.ps1`, ResultPath: `\\server\share\stage\update-result.txt`, TempRoot: `\\server\share\stage`,
		},
	}
	for name, manifest := range tests {
		t.Run(name, func(t *testing.T) {
			if _, _, err := validateManifest(manifest); err != nil {
				t.Fatalf("validateManifest() error = %v", err)
			}
		})
	}
}

func TestWriteManifestRejectsStagedSymlinkEscapes(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "outside")
	if err := os.WriteFile(outsideFile, []byte("outside"), 0o600); err != nil {
		t.Fatalf("WriteFile(%q) error = %v", outsideFile, err)
	}
	tests := map[string]func(*ApplyManifest){
		"source symlink": func(manifest *ApplyManifest) {
			link := filepath.Join(root, "source-link")
			if err := os.Symlink(outsideFile, link); err != nil {
				t.Fatalf("Symlink(%q, %q) error = %v", outsideFile, link, err)
			}
			manifest.SourcePath = link
		},
		"installer symlink": func(manifest *ApplyManifest) {
			link := filepath.Join(root, "installer-link")
			if err := os.Symlink(outsideFile, link); err != nil {
				t.Fatalf("Symlink(%q, %q) error = %v", outsideFile, link, err)
			}
			manifest.InstallerPath = link
		},
		"result parent symlink": func(manifest *ApplyManifest) {
			link := filepath.Join(root, "result-link")
			if err := os.Symlink(outside, link); err != nil {
				t.Fatalf("Symlink(%q, %q) error = %v", outside, link, err)
			}
			manifest.ResultPath = filepath.Join(link, "result.txt")
		},
	}
	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			manifest := validManifestIn(t, root, "linux")
			mutate(&manifest)
			if err := WriteManifest(filepath.Join(root, "apply.manifest"), manifest); err == nil {
				t.Fatal("WriteManifest() error = nil, want symlink rejection")
			}
		})
	}
}

func TestWriteManifestRequiresOutputInsideTempRoot(t *testing.T) {
	root := t.TempDir()
	manifest := validManifestIn(t, root, "linux")
	for name, output := range map[string]string{
		"relative": "apply.manifest",
		"outside":  filepath.Join(t.TempDir(), "apply.manifest"),
	} {
		t.Run(name, func(t *testing.T) {
			if err := WriteManifest(output, manifest); err == nil {
				t.Fatal("WriteManifest() error = nil, want output path rejection")
			}
		})
	}
}

func TestWriteManifestRejectsExistingDestination(t *testing.T) {
	root := t.TempDir()
	manifestPath := filepath.Join(root, "apply.manifest")
	if err := os.WriteFile(manifestPath, []byte("stale"), 0o600); err != nil {
		t.Fatalf("WriteFile(%q) error = %v", manifestPath, err)
	}
	manifest := validManifestIn(t, root, "linux")
	if err := WriteManifest(manifestPath, manifest); err == nil {
		t.Fatalf("WriteManifest(%q) error = nil, want existing destination error", manifestPath)
	}
	contents, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatalf("ReadFile(%q) error = %v", manifestPath, err)
	}
	if !bytes.Equal(contents, []byte("stale")) {
		t.Errorf("WriteManifest() changed existing destination to %q", contents)
	}
}

func TestWriteManifestRejectsInsecureTempRoot(t *testing.T) {
	for name, mode := range map[string]os.FileMode{
		"group writable": 0o720,
		"world writable": 0o702,
		"group readable": 0o740,
		"world readable": 0o704,
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			manifest := validManifestIn(t, root, runtime.GOOS)
			if err := os.Chmod(root, mode); err != nil {
				t.Fatalf("Chmod(%q) error = %v", root, err)
			}
			if err := WriteManifest(filepath.Join(root, "apply.manifest"), manifest); err == nil {
				t.Fatal("WriteManifest() error = nil, want private root permission error")
			}
		})
	}
}

func TestWriteManifestRejectsWritableAncestor(t *testing.T) {
	base := t.TempDir()
	if err := os.Chmod(base, 0o777); err != nil {
		t.Fatalf("Chmod(%q) error = %v", base, err)
	}
	root := filepath.Join(base, "stage")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatalf("Mkdir(%q) error = %v", root, err)
	}
	manifest := validManifestIn(t, root, runtime.GOOS)
	if err := WriteManifest(filepath.Join(root, "apply.manifest"), manifest); err == nil {
		t.Fatal("WriteManifest() error = nil, want writable ancestor error")
	}
}

func TestWriteManifestRejectsSymlinkManifestParent(t *testing.T) {
	root := t.TempDir()
	realParent := filepath.Join(root, "real")
	if err := os.Mkdir(realParent, 0o700); err != nil {
		t.Fatalf("Mkdir(%q) error = %v", realParent, err)
	}
	linkParent := filepath.Join(root, "link")
	if err := os.Symlink(realParent, linkParent); err != nil {
		t.Fatalf("Symlink(%q, %q) error = %v", realParent, linkParent, err)
	}
	manifest := validManifestIn(t, root, "linux")
	if err := WriteManifest(filepath.Join(linkParent, "apply.manifest"), manifest); err == nil {
		t.Fatal("WriteManifest() error = nil, want symlink manifest parent rejection")
	}
}

func TestWriteManifestRejectsSymlinkTempRoot(t *testing.T) {
	realRoot := t.TempDir()
	linkParent := t.TempDir()
	linkRoot := filepath.Join(linkParent, "stage")
	if err := os.Symlink(realRoot, linkRoot); err != nil {
		t.Fatalf("Symlink(%q, %q) error = %v", realRoot, linkRoot, err)
	}
	manifest := validManifestIn(t, realRoot, "linux")
	manifest.TempRoot = linkRoot
	manifest.SourcePath = filepath.Join(linkRoot, "fleetpulse")
	manifest.InstallerPath = filepath.Join(linkRoot, "install.sh")
	manifest.ResultPath = filepath.Join(linkRoot, "result.txt")
	if err := WriteManifest(filepath.Join(linkRoot, "apply.manifest"), manifest); err == nil {
		t.Fatal("WriteManifest() error = nil, want symlink TempRoot rejection")
	}
}
func TestValidateManifestServiceIdentity(t *testing.T) {
	tests := map[string]struct {
		goos    string
		mode    Mode
		service string
		wantErr bool
	}{
		"Linux service":                {goos: "linux", mode: ModeService, service: "fleetpulse.service"},
		"macOS service":                {goos: "darwin", mode: ModeService, service: "com.fleetpulse.agent"},
		"Windows service":              {goos: "windows", mode: ModeService, service: "FleetPulse"},
		"standalone empty":             {goos: "linux", mode: ModeStandalone},
		"standalone service rejected":  {goos: "linux", mode: ModeStandalone, service: "fleetpulse.service", wantErr: true},
		"service empty rejected":       {goos: "linux", mode: ModeService, wantErr: true},
		"Linux wrong service rejected": {goos: "linux", mode: ModeService, service: "com.fleetpulse.agent", wantErr: true},
		"macOS wrong service rejected": {goos: "darwin", mode: ModeService, service: "fleetpulse.service", wantErr: true},
		"Windows wrong case rejected":  {goos: "windows", mode: ModeService, service: "fleetpulse", wantErr: true},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			err := validateManifestService(tc.goos, tc.mode, tc.service)
			if (err != nil) != tc.wantErr {
				t.Fatalf("validateManifestService() error = %v, wantErr %v", err, tc.wantErr)
			}
		})
	}
}

func TestWriteManifestRejectsInvalidValuesBeforeCreatingFile(t *testing.T) {
	tests := map[string]func(*ApplyManifest){
		"zero parent PID":          func(manifest *ApplyManifest) { manifest.ParentPID = 0 },
		"negative parent PID":      func(manifest *ApplyManifest) { manifest.ParentPID = -1 },
		"malformed version":        func(manifest *ApplyManifest) { manifest.Version = "1.2.3" },
		"Docker mode":              func(manifest *ApplyManifest) { manifest.Mode = ModeDocker },
		"empty mode":               func(manifest *ApplyManifest) { manifest.Mode = "" },
		"relative source":          func(manifest *ApplyManifest) { manifest.SourcePath = "stage/fleetpulse" },
		"relative target":          func(manifest *ApplyManifest) { manifest.TargetPath = "bin/fleetpulse" },
		"relative backup":          func(manifest *ApplyManifest) { manifest.BackupPath = "bin/fleetpulse.old" },
		"relative installer":       func(manifest *ApplyManifest) { manifest.InstallerPath = "stage/install.sh" },
		"relative result":          func(manifest *ApplyManifest) { manifest.ResultPath = "stage/result.txt" },
		"relative temp root":       func(manifest *ApplyManifest) { manifest.TempRoot = "stage" },
		"empty source":             func(manifest *ApplyManifest) { manifest.SourcePath = "" },
		"empty target":             func(manifest *ApplyManifest) { manifest.TargetPath = "" },
		"empty backup":             func(manifest *ApplyManifest) { manifest.BackupPath = "" },
		"empty installer":          func(manifest *ApplyManifest) { manifest.InstallerPath = "" },
		"empty result":             func(manifest *ApplyManifest) { manifest.ResultPath = "" },
		"empty temp root":          func(manifest *ApplyManifest) { manifest.TempRoot = "" },
		"target equals backup":     func(manifest *ApplyManifest) { manifest.BackupPath = manifest.TargetPath },
		"unexpected backup":        func(manifest *ApplyManifest) { manifest.BackupPath = manifest.TargetPath + ".bak" },
		"source outside temp root": func(manifest *ApplyManifest) { manifest.SourcePath = "/tmp/stage-escape/fleetpulse" },
		"installer outside root":   func(manifest *ApplyManifest) { manifest.InstallerPath = "/tmp/install.sh" },
		"result outside root":      func(manifest *ApplyManifest) { manifest.ResultPath = "/tmp/update-result.txt" },
		"noncanonical source":      func(manifest *ApplyManifest) { manifest.SourcePath = "/tmp/stage/sub/../fleetpulse" },
		"relative backslash path":  func(manifest *ApplyManifest) { manifest.SourcePath = `stage\fleetpulse` },
		"drive relative path":      func(manifest *ApplyManifest) { manifest.SourcePath = `C:stage\fleetpulse.exe` },
		"Windows source escapes root": func(manifest *ApplyManifest) {
			*manifest = validWindowsManifest()
			manifest.SourcePath = `C:\StageEscape\fleetpulse.exe`
		},
		"Windows installer escapes root": func(manifest *ApplyManifest) {
			*manifest = validWindowsManifest()
			manifest.InstallerPath = `C:\Other\install.ps1`
		},
		"Windows result escapes root": func(manifest *ApplyManifest) {
			*manifest = validWindowsManifest()
			manifest.ResultPath = `C:\Other\update-result.txt`
		},
		"Windows different volume": func(manifest *ApplyManifest) {
			*manifest = validWindowsManifest()
			manifest.SourcePath = `D:\Stage\fleetpulse.exe`
		},
		"Windows target equals backup case-insensitively": func(manifest *ApplyManifest) {
			*manifest = validWindowsManifest()
			manifest.TargetPath = `C:\FleetPulse\FLEETPULSE.EXE`
			manifest.BackupPath = `c:\fleetpulse\fleetpulse.exe`
		},
		"Windows unexpected backup": func(manifest *ApplyManifest) {
			*manifest = validWindowsManifest()
			manifest.BackupPath = manifest.TargetPath + ".bak"
		},
		"Windows alternate data stream": func(manifest *ApplyManifest) {
			*manifest = validWindowsManifest()
			manifest.SourcePath = `C:\Stage\fleetpulse.exe:stream`
		},
		"Windows reserved component": func(manifest *ApplyManifest) {
			*manifest = validWindowsManifest()
			manifest.SourcePath = `C:\Stage\NUL`
		},
		"Windows trailing dot alias": func(manifest *ApplyManifest) {
			*manifest = validWindowsManifest()
			manifest.SourcePath = `C:\Stage\fleetpulse.`
		},
		"Windows trailing space alias": func(manifest *ApplyManifest) {
			*manifest = validWindowsManifest()
			manifest.SourcePath = `C:\Stage\fleetpulse `
		},
		"mixed target path style": func(manifest *ApplyManifest) {
			manifest.TargetPath = `C:\FleetPulse\fleetpulse.exe`
			manifest.BackupPath = manifest.TargetPath + ".old"
		},
	}
	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			manifest := validUnixManifest()
			mutate(&manifest)
			manifestPath := filepath.Join(t.TempDir(), "apply.manifest")
			if err := WriteManifest(manifestPath, manifest); err == nil {
				t.Fatalf("WriteManifest(%q) error = nil, want validation error", manifestPath)
			}
			if _, err := os.Stat(manifestPath); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("Stat(%q) error = %v, want file not created", manifestPath, err)
			}
		})
	}
}

func TestWriteManifestRejectsControlCharactersInEveryStringField(t *testing.T) {
	fields := map[string]func(*ApplyManifest, string){
		"version": func(manifest *ApplyManifest, suffix string) { manifest.Version += suffix },
		"source":  func(manifest *ApplyManifest, suffix string) { manifest.SourcePath += suffix },
		"target": func(manifest *ApplyManifest, suffix string) {
			manifest.TargetPath += suffix
			manifest.BackupPath = manifest.TargetPath + ".old"
		},
		"backup":    func(manifest *ApplyManifest, suffix string) { manifest.BackupPath += suffix },
		"mode":      func(manifest *ApplyManifest, suffix string) { manifest.Mode += Mode(suffix) },
		"service":   func(manifest *ApplyManifest, suffix string) { manifest.ServiceName += suffix },
		"installer": func(manifest *ApplyManifest, suffix string) { manifest.InstallerPath += suffix },
		"result":    func(manifest *ApplyManifest, suffix string) { manifest.ResultPath += suffix },
		"temp root": func(manifest *ApplyManifest, suffix string) { manifest.TempRoot += suffix },
		"target OS": func(manifest *ApplyManifest, suffix string) { manifest.TargetOS += suffix },
	}
	for field, mutate := range fields {
		for name, control := range map[string]string{"tab": "\t", "carriage return": "\r", "newline": "\n"} {
			t.Run(field+"/"+name, func(t *testing.T) {
				manifest := validUnixManifest()
				mutate(&manifest, control)
				if err := WriteManifest(filepath.Join(t.TempDir(), "apply.manifest"), manifest); err == nil {
					t.Fatal("WriteManifest() error = nil, want control-character validation error")
				}
			})
		}
	}
}

func differentTargetOS() string {
	if runtime.GOOS == "windows" {
		return "linux"
	}
	return "windows"
}

func validManifestIn(t *testing.T, root string, goos string) ApplyManifest {
	t.Helper()
	if err := os.Chmod(root, 0o700); err != nil {
		t.Fatalf("Chmod(%q) error = %v", root, err)
	}
	source := filepath.Join(root, "fleetpulse")
	installer := filepath.Join(root, "install.sh")
	if err := os.WriteFile(source, []byte("binary"), 0o700); err != nil {
		t.Fatalf("WriteFile(%q) error = %v", source, err)
	}
	if err := os.WriteFile(installer, []byte("installer"), 0o700); err != nil {
		t.Fatalf("WriteFile(%q) error = %v", installer, err)
	}
	return ApplyManifest{
		TargetOS: goos, ParentPID: 1234, Version: "v1.2.3", SourcePath: source,
		TargetPath: "/usr/local/bin/fleetpulse", BackupPath: "/usr/local/bin/fleetpulse.old",
		Mode: ModeService, ServiceName: serviceForTarget(goos), InstallerPath: installer,
		ResultPath: filepath.Join(root, "update-result.txt"), TempRoot: root,
	}
}

func serviceForTarget(goos string) string {
	switch goos {
	case "linux":
		return "fleetpulse.service"
	case "darwin":
		return "com.fleetpulse.agent"
	case "windows":
		return "FleetPulse"
	default:
		return ""
	}
}

func validUnixManifest() ApplyManifest {
	return ApplyManifest{
		TargetOS: "linux", ParentPID: 1234, Version: "v1.2.3", SourcePath: "/tmp/stage/fleetpulse",
		TargetPath: "/usr/local/bin/fleetpulse", BackupPath: "/usr/local/bin/fleetpulse.old",
		Mode: ModeService, ServiceName: "fleetpulse.service", InstallerPath: "/tmp/stage/install.sh",
		ResultPath: "/tmp/stage/update-result.txt", TempRoot: "/tmp/stage",
	}
}

func validWindowsManifest() ApplyManifest {
	return ApplyManifest{
		TargetOS: "windows", ParentPID: 1234, Version: "v1.2.3", SourcePath: `C:\Stage\fleetpulse.exe`,
		TargetPath: `C:\FleetPulse\fleetpulse.exe`, BackupPath: `C:\FleetPulse\fleetpulse.exe.old`,
		Mode: ModeStandalone, InstallerPath: `C:\Stage\install.ps1`,
		ResultPath: `C:\Stage\update-result.txt`, TempRoot: `C:\Stage`,
	}
}

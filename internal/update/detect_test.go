package update

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

func TestDetectInstallationDocker(t *testing.T) {
	tests := map[string]struct {
		exists  map[string]bool
		cgroup  string
		readErr error
		want    Mode
	}{
		"dockerenv":         {exists: map[string]bool{"/.dockerenv": true}, want: ModeDocker},
		"containerenv":      {exists: map[string]bool{"/run/.containerenv": true}, want: ModeDocker},
		"docker cgroup":     {cgroup: "1:name=systemd:/docker/1234", want: ModeDocker},
		"Kubernetes cgroup": {cgroup: "0::/kubepods/burstable/pod", want: ModeDocker},
		"containerd cgroup": {cgroup: "0::/system.slice/containerd/runtime", want: ModeDocker},
		"cgroup read error": {readErr: errors.New("read denied"), want: ModeStandalone},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			probe := standaloneProbe()
			probe.Exists = func(name string) bool { return tc.exists[name] }
			probe.ReadFile = func(name string) ([]byte, error) {
				if name == "/proc/1/cgroup" {
					return []byte(tc.cgroup), tc.readErr
				}
				return nil, fs.ErrNotExist
			}
			got, err := DetectInstallation(context.Background(), "linux", "/usr/local/bin/fleetpulse", probe)
			if err != nil {
				t.Fatalf("DetectInstallation() error = %v", err)
			}
			if got.Mode != tc.want {
				t.Errorf("DetectInstallation() Mode = %q, want %q", got.Mode, tc.want)
			}
		})
	}
}

func TestDetectInstallationDoesNotProbeContainersOutsideLinux(t *testing.T) {
	probe := standaloneProbe()
	probe.Exists = func(string) bool { return true }
	probe.ReadFile = func(name string) ([]byte, error) {
		if name == "/proc/1/cgroup" {
			return []byte("0::/docker/1234"), nil
		}
		return nil, fs.ErrNotExist
	}

	got, err := DetectInstallation(context.Background(), "darwin", "/usr/local/bin/fleetpulse", probe)
	if err != nil {
		t.Fatalf("DetectInstallation() error = %v", err)
	}
	if got.Mode != ModeStandalone {
		t.Errorf("DetectInstallation() Mode = %q, want %q", got.Mode, ModeStandalone)
	}
}

func TestDetectInstallationDockerBeforeExecutableResolution(t *testing.T) {
	probe := standaloneProbe()
	probe.Exists = func(name string) bool { return name == "/.dockerenv" }
	probe.Resolve = func(string) (string, error) { return "", fs.ErrNotExist }

	got, err := DetectInstallation(context.Background(), "linux", "/missing/fleetpulse", probe)
	if err != nil {
		t.Fatalf("DetectInstallation() error = %v", err)
	}
	want := Installation{Mode: ModeDocker}
	if got != want {
		t.Errorf("DetectInstallation() = %#v, want %#v", got, want)
	}
}

func TestParseSystemdExecStart(t *testing.T) {
	tests := map[string]struct {
		input   string
		want    string
		wantErr bool
	}{
		"show fixture": {
			input: "{ path=/usr/local/bin/fleetpulse ; argv[]=/usr/local/bin/fleetpulse serve -config /etc/fleetpulse/fleetpulse.json ; ignore_errors=no ; start_time=[n/a] ; stop_time=[n/a] ; pid=0 ; code=(null) ; status=0/0 }",
			want:  "/usr/local/bin/fleetpulse",
		},
		"missing executable":  {input: "{ argv[]=/usr/local/bin/fleetpulse serve ; }", wantErr: true},
		"relative executable": {input: "{ path=fleetpulse ; argv[]=fleetpulse serve ; }", wantErr: true},
		"malformed quote":     {input: "{ path=\"/usr/local/bin/fleetpulse ; argv[]=fleetpulse ; }", wantErr: true},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := parseSystemdExecStart(tc.input)
			if (err != nil) != tc.wantErr {
				t.Fatalf("parseSystemdExecStart(%q) error = %v, wantErr %v", tc.input, err, tc.wantErr)
			}
			if got != tc.want {
				t.Errorf("parseSystemdExecStart(%q) = %q, want %q", tc.input, got, tc.want)
			}
		})
	}
}

func TestParseLaunchdProgram(t *testing.T) {
	valid := `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict><key>Label</key><string>com.fleetpulse.agent</string><key>ProgramArguments</key><array><string>/usr/local/bin/fleetpulse</string><string>serve</string></array></dict></plist>`
	tests := map[string]struct {
		input   string
		want    string
		wantErr bool
	}{
		"ProgramArguments first item": {input: valid, want: "/usr/local/bin/fleetpulse"},
		"missing executable":          {input: `<plist><dict><key>ProgramArguments</key><array></array></dict></plist>`, wantErr: true},
		"relative executable":         {input: `<plist><dict><key>ProgramArguments</key><array><string>fleetpulse</string></array></dict></plist>`, wantErr: true},
		"malformed XML":               {input: `<plist><dict><key>ProgramArguments</key><array><string>/usr/local/bin/fleetpulse</array></dict></plist>`, wantErr: true},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := parseLaunchdProgram([]byte(tc.input))
			if (err != nil) != tc.wantErr {
				t.Fatalf("parseLaunchdProgram() error = %v, wantErr %v", err, tc.wantErr)
			}
			if got != tc.want {
				t.Errorf("parseLaunchdProgram() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestParseWindowsBinaryPath(t *testing.T) {
	tests := map[string]struct {
		input   string
		want    string
		wantErr bool
	}{
		"quoted fixture": {
			input: `"C:\Program Files\FleetPulse\fleetpulse.exe" serve -config "C:\ProgramData\FleetPulse\fleetpulse.json"`,
			want:  `C:\Program Files\FleetPulse\fleetpulse.exe`,
		},
		"unquoted":             {input: `C:\FleetPulse\fleetpulse.exe serve`, want: `C:\FleetPulse\fleetpulse.exe`},
		"mixed separators":     {input: `C:/FleetPulse\bin/../fleetpulse.exe serve`, want: `C:\FleetPulse\fleetpulse.exe`},
		"UNC":                  {input: `\\server\share\FleetPulse\fleetpulse.exe serve`, want: `\\server\share\FleetPulse\fleetpulse.exe`},
		"UNC mixed separators": {input: `//server/share/FleetPulse/bin/../fleetpulse.exe serve`, want: `\\server\share\FleetPulse\fleetpulse.exe`},
		"missing executable":   {input: "", wantErr: true},
		"relative executable":  {input: `fleetpulse.exe serve`, wantErr: true},
		"malformed quote":      {input: `"C:\Program Files\FleetPulse\fleetpulse.exe serve`, wantErr: true},
		"drive above root":     {input: `C:\..\other\fleetpulse.exe serve`, wantErr: true},
		"UNC above root":       {input: `\\server\share\..\other\fleetpulse.exe serve`, wantErr: true},
		"UNC missing share":    {input: `\\server\fleetpulse.exe serve`, wantErr: true},
		"device path":          {input: `\\.\C:\FleetPulse\fleetpulse.exe serve`, wantErr: true},
		"namespace path":       {input: `\\?\C:\FleetPulse\fleetpulse.exe serve`, wantErr: true},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := parseWindowsBinaryPath(tc.input)
			if (err != nil) != tc.wantErr {
				t.Fatalf("parseWindowsBinaryPath(%q) error = %v, wantErr %v", tc.input, err, tc.wantErr)
			}
			if got != tc.want {
				t.Errorf("parseWindowsBinaryPath(%q) = %q, want %q", tc.input, got, tc.want)
			}
		})
	}
}

func TestDetectInstallation(t *testing.T) {
	tests := map[string]struct {
		goos       string
		executable string
		configure  func(*Probe)
		want       Installation
		wantErr    bool
	}{
		"matching systemd service with ExecStart first": {
			goos: "linux", executable: "/current/fleetpulse",
			configure: func(probe *Probe) {
				probe.Command = func(ctx context.Context, name string, args ...string) ([]byte, error) {
					wantArgs := []string{"show", "fleetpulse.service", "--property=LoadState", "--property=ExecStart"}
					if name != "systemctl" || !slices.Equal(args, wantArgs) {
						return nil, errors.New("unexpected systemctl command")
					}
					return []byte("ExecStart={ path=/service/fleetpulse ; argv[]=/service/fleetpulse serve ; }\nLoadState=loaded\n"), nil
				}
				probe.Resolve = resolver(map[string]string{"/current/fleetpulse": "/resolved/fleetpulse", "/service/fleetpulse": "/resolved/fleetpulse"})
			},
			want: Installation{Mode: ModeService, TargetPath: "/resolved/fleetpulse", ServiceName: "fleetpulse.service", NeedsElevation: true},
		},
		"matching launchd service": {
			goos: "darwin", executable: "/current/fleetpulse",
			configure: func(probe *Probe) {
				probe.ReadFile = func(name string) ([]byte, error) {
					if name == "/proc/1/cgroup" {
						return nil, fs.ErrNotExist
					}
					if name != "/Library/LaunchDaemons/com.fleetpulse.agent.plist" {
						return nil, errors.New("unexpected file")
					}
					return []byte(`<plist><dict><key>ProgramArguments</key><array><string>/service/fleetpulse</string><string>serve</string></array></dict></plist>`), nil
				}
				probe.Resolve = resolver(map[string]string{"/current/fleetpulse": "/resolved/fleetpulse", "/service/fleetpulse": "/resolved/fleetpulse"})
			},
			want: Installation{Mode: ModeService, TargetPath: "/resolved/fleetpulse", ServiceName: "com.fleetpulse.agent", NeedsElevation: true},
		},
		"matching Windows service case insensitive": {
			goos: "windows", executable: `C:\Program Files\FleetPulse\FLEETPULSE.EXE`,
			configure: func(probe *Probe) {
				probe.Command = func(ctx context.Context, name string, args ...string) ([]byte, error) {
					if name != "sc.exe" || !slices.Equal(args, []string{"qc", "FleetPulse"}) {
						return nil, errors.New("unexpected sc command")
					}
					return []byte("SERVICE_NAME: FleetPulse\r\n        BINARY_PATH_NAME   : \"C:\\Program Files\\FleetPulse\\fleetpulse.exe\" serve -config \"C:\\ProgramData\\FleetPulse\\fleetpulse.json\"\r\n"), nil
				}
			},
			want: Installation{Mode: ModeService, TargetPath: `C:\Program Files\FleetPulse\fleetpulse.exe`, ServiceName: "FleetPulse", NeedsElevation: true},
		},
		"absent systemd service with sparse output": {
			goos: "linux", executable: "/link/fleetpulse",
			configure: func(probe *Probe) {
				probe.Command = func(context.Context, string, ...string) ([]byte, error) { return []byte("LoadState=not-found\n"), nil }
				probe.Resolve = resolver(map[string]string{"/link/fleetpulse": "/resolved/fleetpulse"})
			},
			want: Installation{Mode: ModeStandalone, TargetPath: "/resolved/fleetpulse"},
		},
		"absent launchd service": {
			goos: "darwin", executable: "/usr/local/bin/fleetpulse",
			want: Installation{Mode: ModeStandalone, TargetPath: "/usr/local/bin/fleetpulse"},
		},
		"absent Windows service": {
			goos: "windows", executable: `C:\FleetPulse\fleetpulse.exe`,
			configure: func(probe *Probe) {
				probe.Command = func(context.Context, string, ...string) ([]byte, error) {
					return []byte("[SC] OpenService FAILED 1060:\r\nThe specified service does not exist as an installed service.\r\n"), errors.New("exit status 1060")
				}
			},
			want: Installation{Mode: ModeStandalone, TargetPath: `C:\FleetPulse\fleetpulse.exe`},
		},
		"service uses another binary": {
			goos: "linux", executable: "/current/fleetpulse",
			configure: func(probe *Probe) {
				probe.Command = func(context.Context, string, ...string) ([]byte, error) {
					return []byte("LoadState=loaded\nExecStart={ path=/other/fleetpulse ; argv[]=/other/fleetpulse serve ; }\n"), nil
				}
			},
			want: Installation{Mode: ModeStandalone, TargetPath: "/current/fleetpulse"},
		},
		"systemd manager failure": {
			goos: "linux", executable: "/current/fleetpulse",
			configure: func(probe *Probe) {
				probe.Command = func(context.Context, string, ...string) ([]byte, error) {
					return []byte("connection failed"), errors.New("exit status 1")
				}
			},
			wantErr: true,
		},
		"launchd read failure": {
			goos: "darwin", executable: "/current/fleetpulse",
			configure: func(probe *Probe) {
				probe.ReadFile = func(name string) ([]byte, error) {
					if name == "/proc/1/cgroup" {
						return nil, fs.ErrNotExist
					}
					return nil, errors.New("permission denied")
				}
			},
			wantErr: true,
		},
		"Windows manager failure": {
			goos: "windows", executable: `C:\FleetPulse\fleetpulse.exe`,
			configure: func(probe *Probe) {
				probe.Command = func(context.Context, string, ...string) ([]byte, error) {
					return []byte("[SC] OpenSCManager FAILED 5"), errors.New("exit status 5")
				}
			},
			wantErr: true,
		},
		"unwritable Unix target": {
			goos: "linux", executable: "/opt/fleetpulse",
			configure: func(probe *Probe) {
				probe.CanReplace = func(name string) bool { return name != "/opt/fleetpulse" }
			},
			want: Installation{Mode: ModeStandalone, TargetPath: "/opt/fleetpulse", NeedsElevation: true},
		},
		"unwritable Unix parent": {
			goos: "darwin", executable: "/opt/fleetpulse",
			configure: func(probe *Probe) {
				probe.Writable = func(name string) bool { return name != "/opt" }
			},
			want: Installation{Mode: ModeStandalone, TargetPath: "/opt/fleetpulse", NeedsElevation: true},
		},
		"writable standalone": {
			goos: "linux", executable: "/home/user/fleetpulse",
			want: Installation{Mode: ModeStandalone, TargetPath: "/home/user/fleetpulse"},
		},
		"unwritable Windows target": {
			goos: "windows", executable: `C:\Program Files\FleetPulse\fleetpulse.exe`,
			configure: func(probe *Probe) {
				probe.CanReplace = func(name string) bool { return name != `C:\Program Files\FleetPulse\fleetpulse.exe` }
			},
			want: Installation{Mode: ModeStandalone, TargetPath: `C:\Program Files\FleetPulse\fleetpulse.exe`, NeedsElevation: true},
		},
		"unwritable Windows parent": {
			goos: "windows", executable: `C:\Program Files\FleetPulse\fleetpulse.exe`,
			configure: func(probe *Probe) {
				probe.Writable = func(name string) bool { return name != `C:\Program Files\FleetPulse` }
			},
			want: Installation{Mode: ModeStandalone, TargetPath: `C:\Program Files\FleetPulse\fleetpulse.exe`, NeedsElevation: true},
		},
		"writable Windows standalone": {
			goos: "windows", executable: `C:\Users\user\fleetpulse.exe`,
			want: Installation{Mode: ModeStandalone, TargetPath: `C:\Users\user\fleetpulse.exe`},
		},
		"writable non-system Program Files path": {
			goos: "windows", executable: `D:\Program Files\FleetPulse\fleetpulse.exe`,
			configure: func(probe *Probe) {
				probe.CanReplace = func(string) bool { return true }
			},
			want: Installation{Mode: ModeStandalone, TargetPath: `D:\Program Files\FleetPulse\fleetpulse.exe`},
		},
		"replacement denial requires elevation despite writable parent": {
			goos: "windows", executable: `D:\Apps\FleetPulse\fleetpulse.exe`,
			configure: func(probe *Probe) {
				probe.CanReplace = func(string) bool { return false }
				probe.Writable = func(string) bool { return true }
			},
			want: Installation{Mode: ModeStandalone, TargetPath: `D:\Apps\FleetPulse\fleetpulse.exe`, NeedsElevation: true},
		},
		"Windows user target ignores executable write lock": {
			goos: "windows", executable: `C:\Users\user\fleetpulse.exe`,
			configure: func(probe *Probe) {
				probe.Writable = func(name string) bool { return name != `C:\Users\user\fleetpulse.exe` }
				probe.CanReplace = func(string) bool { return true }
			},
			want: Installation{Mode: ModeStandalone, TargetPath: `C:\Users\user\fleetpulse.exe`},
		},
		"Windows extended drive resolver result": {
			goos: "windows", executable: `C:\Users\user\fleetpulse.exe`,
			configure: func(probe *Probe) {
				probe.Resolve = func(string) (string, error) { return `\\?\C:\Users\user\fleetpulse.exe`, nil }
			},
			want: Installation{Mode: ModeStandalone, TargetPath: `C:\Users\user\fleetpulse.exe`},
		},
		"Windows extended UNC resolver result": {
			goos: "windows", executable: `\\server\share\FleetPulse\fleetpulse.exe`,
			configure: func(probe *Probe) {
				probe.Resolve = func(string) (string, error) { return `\\?\UNC\server\share\FleetPulse\fleetpulse.exe`, nil }
			},
			want: Installation{Mode: ModeStandalone, TargetPath: `\\server\share\FleetPulse\fleetpulse.exe`},
		},
		"Windows extended resolver comparison": {
			goos: "windows", executable: `C:\FleetPulse\fleetpulse.exe`,
			configure: func(probe *Probe) {
				probe.Command = func(context.Context, string, ...string) ([]byte, error) {
					return []byte("BINARY_PATH_NAME : C:\\FleetPulse\\fleetpulse.exe\r\n"), nil
				}
				probe.Resolve = func(string) (string, error) { return `\\?\C:\FleetPulse\fleetpulse.exe`, nil }
			},
			want: Installation{Mode: ModeService, TargetPath: `C:\FleetPulse\fleetpulse.exe`, ServiceName: "FleetPulse", NeedsElevation: true},
		},
		"Windows malformed extended resolver result": {
			goos: "windows", executable: `C:\FleetPulse\fleetpulse.exe`,
			configure: func(probe *Probe) {
				probe.Resolve = func(string) (string, error) { return `\\?\Volume{abc}\fleetpulse.exe`, nil }
			},
			wantErr: true,
		},
		"unsupported target": {
			goos: "freebsd", executable: "/usr/local/bin/fleetpulse", wantErr: true,
		},
		"current executable resolution failure": {
			goos: "linux", executable: "/missing/fleetpulse",
			configure: func(probe *Probe) {
				probe.Resolve = func(string) (string, error) { return "", fs.ErrNotExist }
			},
			wantErr: true,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			probe := standaloneProbe()
			if tc.configure != nil {
				tc.configure(&probe)
			}
			got, err := DetectInstallation(context.Background(), tc.goos, tc.executable, probe)
			if (err != nil) != tc.wantErr {
				t.Fatalf("DetectInstallation(%q, %q) error = %v, wantErr %v", tc.goos, tc.executable, err, tc.wantErr)
			}
			if got != tc.want {
				t.Errorf("DetectInstallation(%q, %q) = %#v, want %#v", tc.goos, tc.executable, got, tc.want)
			}
		})
	}
}

func TestReplacementAuthorizationDecision(t *testing.T) {
	tests := map[string]struct {
		checkSucceeded bool
		authorized     bool
		want           bool
	}{
		"AccessCheck grants DELETE":         {checkSucceeded: true, authorized: true, want: true},
		"AccessCheck denies DELETE":         {checkSucceeded: true, authorized: false},
		"sharing error proves no authority": {authorized: true},
		"security API failure is ambiguous": {},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if got := replacementAuthorized(tc.checkSucceeded, tc.authorized); got != tc.want {
				t.Errorf("replacementAuthorized(%v, %v) = %v, want %v", tc.checkSucceeded, tc.authorized, got, tc.want)
			}
		})
	}
}

func TestEffectiveAccessDecision(t *testing.T) {
	tests := map[string]struct {
		errno uintptr
		want  bool
	}{
		"allowed":                      {want: true},
		"denied":                       {errno: 13},
		"unsupported is ambiguous":     {errno: 38},
		"seccomp blocked is ambiguous": {errno: 1},
		"invalid result is ambiguous":  {errno: 22},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if got := effectiveAccessAllowed(tc.errno); got != tc.want {
				t.Errorf("effectiveAccessAllowed(%d) = %v, want %v", tc.errno, got, tc.want)
			}
		})
	}
}

func TestDarwinReplacementAuthorizationDecision(t *testing.T) {
	tests := map[string]struct {
		targetDeleteAllowed      bool
		parentDeleteChildAllowed bool
		targetFlags              uint32
		want                     bool
	}{
		"target delete grants replacement":       {targetDeleteAllowed: true, want: true},
		"parent delete child grants replacement": {parentDeleteChildAllowed: true, want: true},
		"neither ACL grants replacement":         {},
		"user immutable target":                  {targetDeleteAllowed: true, targetFlags: 0x00000002},
		"user append-only target":                {targetDeleteAllowed: true, targetFlags: 0x00000004},
		"system immutable target":                {targetDeleteAllowed: true, targetFlags: 0x00020000},
		"system append-only target":              {targetDeleteAllowed: true, targetFlags: 0x00040000},
		"system nounlink target":                 {targetDeleteAllowed: true, targetFlags: 0x00100000},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if got := darwinReplacementAuthorized(tc.targetDeleteAllowed, tc.parentDeleteChildAllowed, tc.targetFlags); got != tc.want {
				t.Errorf("darwinReplacementAuthorized(%v, %v, %#x) = %v, want %v", tc.targetDeleteAllowed, tc.parentDeleteChildAllowed, tc.targetFlags, got, tc.want)
			}
		})
	}
}

func TestStickyDirectoryReplacementDecision(t *testing.T) {
	tests := map[string]struct {
		sticky    bool
		effective uint32
		parent    uint32
		target    uint32
		want      bool
	}{
		"ordinary directory":            {effective: 1000, parent: 2000, target: 3000, want: true},
		"root override":                 {sticky: true, parent: 2000, target: 3000, want: true},
		"sticky directory owner":        {sticky: true, effective: 1000, parent: 1000, target: 3000, want: true},
		"sticky target owner":           {sticky: true, effective: 1000, parent: 2000, target: 1000, want: true},
		"sticky unrelated target owner": {sticky: true, effective: 1000, parent: 2000, target: 3000},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if got := stickyReplacementAuthorized(tc.sticky, tc.effective, tc.parent, tc.target); got != tc.want {
				t.Errorf("stickyReplacementAuthorized(%v, %d, %d, %d) = %v, want %v", tc.sticky, tc.effective, tc.parent, tc.target, got, tc.want)
			}
		})
	}
}

func TestDefaultProbeCanReplaceUsesEffectiveParentAccess(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux effective-access semantics")
	}
	directory := t.TempDir()
	target := filepath.Join(directory, "fleetpulse")
	if err := os.WriteFile(target, []byte("binary"), 0o400); err != nil {
		t.Fatalf("WriteFile(%q) error = %v", target, err)
	}
	probe := DefaultProbe()
	if !probe.CanReplace(target) {
		t.Errorf("DefaultProbe().CanReplace(%q) = false, want true from effective parent replacement permissions", target)
	}
	if err := os.Chmod(directory, 0o600); err != nil {
		t.Fatalf("Chmod(%q) error = %v", directory, err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(directory, 0o700); err != nil {
			t.Errorf("Chmod(%q) cleanup error = %v", directory, err)
		}
	})
	if probe.CanReplace(target) {
		t.Errorf("DefaultProbe().CanReplace(%q) = true, want false without effective parent execute access", target)
	}
}

func TestDarwinReplacementProbeDoesNotTouchTarget(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS replacement semantics")
	}
	directory := t.TempDir()
	target := filepath.Join(directory, "fleetpulse")
	contents := []byte("running binary")
	if err := os.WriteFile(target, contents, 0o700); err != nil {
		t.Fatalf("WriteFile(%q) error = %v", target, err)
	}
	before, err := os.Stat(target)
	if err != nil {
		t.Fatalf("Stat(%q) error = %v", target, err)
	}
	if !DefaultProbe().CanReplace(target) {
		t.Errorf("DefaultProbe().CanReplace(%q) = false, want true for ordinary writable macOS path", target)
	}
	after, err := os.Stat(target)
	if err != nil {
		t.Fatalf("Stat(%q) after probe error = %v", target, err)
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("ReadFile(%q) after probe error = %v", target, err)
	}
	if !before.ModTime().Equal(after.ModTime()) || string(got) != string(contents) {
		t.Errorf("DefaultProbe().CanReplace(%q) mutated target", target)
	}
}

func TestDefaultProbeCanReplaceStickyOwnedTarget(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux sticky-directory semantics")
	}
	directory := t.TempDir()
	target := filepath.Join(directory, "fleetpulse")
	if err := os.WriteFile(target, []byte("binary"), 0o400); err != nil {
		t.Fatalf("WriteFile(%q) error = %v", target, err)
	}
	if err := os.Chmod(directory, 0o1777); err != nil {
		t.Fatalf("Chmod(%q) error = %v", directory, err)
	}
	if !DefaultProbe().CanReplace(target) {
		t.Errorf("DefaultProbe().CanReplace(%q) = false, want true for sticky-directory target owner", target)
	}
}

func TestDefaultProbeResolvesUnixSymlinkChain(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix symlink chain")
	}
	directory := t.TempDir()
	target := filepath.Join(directory, "fleetpulse")
	second := filepath.Join(directory, "fleetpulse-second")
	first := filepath.Join(directory, "fleetpulse-first")
	if err := os.WriteFile(target, []byte("binary"), 0o700); err != nil {
		t.Fatalf("WriteFile(%q) error = %v", target, err)
	}
	if err := os.Symlink(target, second); err != nil {
		t.Fatalf("Symlink(%q, %q) error = %v", target, second, err)
	}
	if err := os.Symlink(second, first); err != nil {
		t.Fatalf("Symlink(%q, %q) error = %v", second, first, err)
	}

	probe := DefaultProbe()
	got, err := probe.Resolve(first)
	if err != nil {
		t.Fatalf("DefaultProbe().Resolve(%q) error = %v", first, err)
	}
	if got != target {
		t.Errorf("DefaultProbe().Resolve(%q) = %q, want %q", first, got, target)
	}
}

func TestDefaultProbeHasProductionFunctions(t *testing.T) {
	probe := DefaultProbe()
	if err := validateProbe(probe); err != nil {
		t.Fatalf("validateProbe(DefaultProbe()) error = %v", err)
	}
}

func TestDetectInstallationRejectsIncompleteProbe(t *testing.T) {
	_, err := DetectInstallation(context.Background(), "linux", "/usr/local/bin/fleetpulse", Probe{})
	if err == nil {
		t.Fatal("DetectInstallation() error = nil, want incomplete probe error")
	}
}

func standaloneProbe() Probe {
	return Probe{
		Exists:   func(string) bool { return false },
		ReadFile: func(string) ([]byte, error) { return nil, fs.ErrNotExist },
		Command: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			switch name {
			case "systemctl":
				return []byte("LoadState=not-found\n"), nil
			case "sc.exe":
				return []byte("[SC] OpenService FAILED 1060"), errors.New("exit status 1060")
			default:
				return nil, errors.New("unexpected command")
			}
		},
		Writable:   func(string) bool { return true },
		CanReplace: func(string) bool { return true },
		Resolve:    func(name string) (string, error) { return name, nil },
	}
}

func resolver(paths map[string]string) func(string) (string, error) {
	return func(name string) (string, error) {
		if resolved, ok := paths[name]; ok {
			return resolved, nil
		}
		return name, nil
	}
}

# FleetPulse Self-Update and Version Commands Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Add human-readable version reporting and safe, verified, rollback-capable self-updates for FleetPulse on Linux, macOS, and Windows.

**Architecture:** Keep CLI parsing and prompts in `cmd/fleetpulse`, and put release lookup, artifact selection, checksum verification, safe extraction, installation detection, staging, manifest generation, and helper launch in a focused `internal/update` package. A verified platform helper waits for the CLI process to exit, backs up the current executable, installs and verifies the selected version, restarts a matching FleetPulse service when present, and restores the backup on failure.

**Tech Stack:** Go 1.26 standard library, POSIX shell, PowerShell, GitHub Releases HTTP API, SHA-256, tar/gzip, zip, systemd, launchd, Windows Service Control Manager.

**Spec:** `docs/superpowers/specs/2026-08-22-self-update-version-design.md`

## Global Constraints

- Preserve the existing no-third-party-module policy in `go.mod`.
- Support Linux `amd64`/`arm64`, macOS `amd64`/`arm64`, and Windows `amd64`.
- Use stable GitHub releases by default and exact `--version vMAJOR.MINOR.PATCH[-PRERELEASE]` selection when requested.
- Keep command output human-readable only; do not add JSON output.
- Require confirmation unless `--yes` is supplied.
- Support installer-managed FleetPulse services and standalone binaries.
- Reject Docker/container self-update without changing the installation.
- Verify the external `.sha256` asset before extracting or executing archive contents.
- Retain exactly one `<target>.old` backup after success and automatically restore it after installation, version-verification, or service-start failure.
- Never print `GITHUB_TOKEN` or include it in the update manifest.
- Do not add source comments unless the user explicitly requests comments.
- Do not create git commits unless the user explicitly requests commits during execution.

## File Structure

- `cmd/fleetpulse/main.go`: register `version` and `update`, parse flags, print status, prompt, map errors to exit codes.
- `cmd/fleetpulse/main_test.go`: CLI version/update behavior through injected dependencies.
- `internal/update/version.go`: release-tag validation and semantic comparison.
- `internal/update/version_test.go`: version table tests.
- `internal/update/artifact.go`: supported target mapping and deterministic release URLs.
- `internal/update/artifact_test.go`: artifact matrix tests.
- `internal/update/client.go`: bounded GitHub metadata and asset HTTP access.
- `internal/update/client_test.go`: local HTTP server tests, token redaction, statuses, limits, and cancellation.
- `internal/update/checksum.go`: expected-file SHA-256 parsing and verification.
- `internal/update/checksum_test.go`: valid, malformed, wrong-name, and mismatch cases.
- `internal/update/extract.go`: safe tar.gz and zip extraction into a private staging directory.
- `internal/update/extract_test.go`: valid package and malicious archive tests.
- `internal/update/detect.go`: container detection and common installation model.
- `internal/update/detect_unix.go`: systemd/launchd service-path parsing and Unix elevation decisions.
- `internal/update/detect_windows.go`: Windows service-path parsing and Windows installation decisions.
- `internal/update/detect_test.go`: platform-independent detection fixtures.
- `internal/update/manifest.go`: strict tab-delimited helper manifest and result paths.
- `internal/update/manifest_test.go`: manifest ordering, validation, permissions, and secret absence.
- `internal/update/launch.go`: direct, sudo, and PowerShell helper process launch.
- `internal/update/launch_test.go`: launch command, stream inheritance, and start-failure tests.
- `internal/update/manager.go`: inspect, stage, and launch orchestration.
- `internal/update/manager_test.go`: local-release integration flow and dependency-failure tests.
- `packaging/linux/update-helper.sh`: Linux replacement, service handling, verification, and rollback.
- `packaging/macos/update-helper.sh`: macOS replacement, service handling, verification, and rollback.
- `packaging/windows/update-helper.ps1`: Windows replacement after process exit, UAC retry, service handling, verification, result recording, and rollback.
- `packaging/windows/install.ps1`: stop an existing service before copying over its executable.
- `tests/update-helper-linux.sh`: temporary-target Linux helper scenarios with fake `systemctl` and installer.
- `tests/update-helper-macos.sh`: temporary-target macOS helper scenarios with fake `launchctl` and installer.
- `tests/update-helper-windows.ps1`: temporary-target Windows helper scenarios with fake service commands.
- `scripts/build-release-artifact.sh`: include the matching update helper in each archive.
- `tests/release-artifact-layout.sh`: require the helper in every supported artifact.
- `.github/workflows/ci.yml`: parse and run helper tests.
- `.github/workflows/release.yml`: apply the same pre-release helper checks.
- `README.md`: expose version and update examples.
- `docs/CLI_REFERENCE.md`: command syntax, flags, and output.
- `docs/UPGRADE_ROLLBACK.md`: update, `.old`, rollback, Docker, and recovery behavior.
- `docs/RELEASE.md`: document helper-bearing archive compatibility.

---

### Task 1: Version Command and Canonical Release Identity

**Files:**
- Modify: `cmd/fleetpulse/main.go:17-54`
- Modify: `cmd/fleetpulse/main_test.go`

**Interfaces:**
- Produces: `const releaseRepository = "OozoraHaruto/Fleet-Pulse-CLI"`
- Produces: `type buildInfo struct { Version string; Commit string; GOOS string; GOARCH string }`
- Produces: `func runVersion(args []string, stdout io.Writer, stderr io.Writer, build buildInfo) int`
- Consumes later: `buildInfo` is passed to update inspection and output.

- [ ] **Step 1: Add failing CLI tests for release, development, and invalid version invocations**

Add tests that temporarily set linker variables only through `buildInfo`, not package globals:

```go
func TestRunVersionPrintsBuildInformation(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := runVersion(nil, &stdout, &stderr, buildInfo{
		Version: "v1.2.3",
		Commit:  "0123456789abcdef",
		GOOS:    "linux",
		GOARCH:  "amd64",
	})

	if code != 0 {
		t.Fatalf("runVersion() exit code = %d, want 0; stderr = %s", code, stderr.String())
	}
	want := "FleetPulse v1.2.3\nCommit: 0123456789abcdef\nPlatform: linux/amd64\n"
	if stdout.String() != want {
		t.Fatalf("runVersion() stdout = %q, want %q", stdout.String(), want)
	}
}

func TestRunVersionRejectsArguments(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := runVersion([]string{"extra"}, &stdout, &stderr, buildInfo{})
	if code != 2 {
		t.Fatalf("runVersion() exit code = %d, want 2", code)
	}
	if !strings.Contains(stderr.String(), "version command does not accept arguments") {
		t.Fatalf("runVersion() stderr = %q", stderr.String())
	}
}
```

Add a dispatch test calling `run([]string{"version"}, ...)` after setting `version` and `commit`, and require `runtime.GOOS/runtime.GOARCH` in output.

- [ ] **Step 2: Run the focused tests and verify they fail**

Run: `go test ./cmd/fleetpulse -run 'TestRunVersion|TestRunDispatchesVersion' -count=1`

Expected: compilation failure because `buildInfo` and `runVersion` do not exist, followed by dispatch failure until `version` is registered.

- [ ] **Step 3: Implement the minimal version command and canonical repository constant**

Add:

```go
const releaseRepository = "OozoraHaruto/Fleet-Pulse-CLI"

type buildInfo struct {
	Version string
	Commit  string
	GOOS    string
	GOARCH  string
}

func currentBuildInfo() buildInfo {
	return buildInfo{
		Version: version,
		Commit:  commit,
		GOOS:    runtime.GOOS,
		GOARCH:  runtime.GOARCH,
	}
}

func runVersion(args []string, stdout io.Writer, stderr io.Writer, build buildInfo) int {
	if len(args) != 0 {
		fmt.Fprintln(stderr, "version command does not accept arguments")
		return 2
	}
	fmt.Fprintf(stdout, "FleetPulse %s\n", build.Version)
	fmt.Fprintf(stdout, "Commit: %s\n", build.Commit)
	fmt.Fprintf(stdout, "Platform: %s/%s\n", build.GOOS, build.GOARCH)
	return 0
}
```

Import `runtime`, register `case "version"`, and pass `currentBuildInfo()`.

Change the startup banner repository URL to `https://github.com/OozoraHaruto/Fleet-Pulse-CLI` so display and update identity agree.

- [ ] **Step 4: Run focused and package tests**

Run: `gofmt -w cmd/fleetpulse/main.go cmd/fleetpulse/main_test.go && go test ./cmd/fleetpulse -count=1`

Expected: PASS.

- [ ] **Step 5: Inspect the task diff**

Run: `git diff --check && git diff -- cmd/fleetpulse/main.go cmd/fleetpulse/main_test.go`

Expected: no whitespace errors; only version-command and repository-identity changes.

---

### Task 2: Release Version and Artifact Selection Primitives

**Files:**
- Create: `internal/update/version.go`
- Create: `internal/update/version_test.go`
- Create: `internal/update/artifact.go`
- Create: `internal/update/artifact_test.go`

**Interfaces:**
- Produces: `func ValidateReleaseTag(tag string) error`
- Produces: `func CompareReleaseTags(current string, target string) (comparison int, comparable bool, err error)`
- Produces: `type Artifact struct { ArchiveName string; ChecksumName string; PackageDir string; BinaryName string; HelperName string; InstallerName string }`
- Produces: `func SelectArtifact(version string, goos string, goarch string) (Artifact, error)`
- Produces: `func ReleaseAPIURL(repository string, requestedVersion string) string`
- Produces: `func AssetURL(repository string, version string, name string) string`

- [ ] **Step 1: Write table-driven failing version tests**

Use tables containing these exact cases:

```go
func TestValidateReleaseTag(t *testing.T) {
	tests := map[string]struct {
		tag     string
		wantErr bool
	}{
		"stable":           {tag: "v1.2.3"},
		"prerelease":       {tag: "v1.2.3-ci.7.abcdef0"},
		"missing v":        {tag: "1.2.3", wantErr: true},
		"missing patch":    {tag: "v1.2", wantErr: true},
		"path separator":   {tag: "v1.2.3/asset", wantErr: true},
		"query delimiter":  {tag: "v1.2.3?x=1", wantErr: true},
		"empty identifier": {tag: "v1.2.3-", wantErr: true},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			err := ValidateReleaseTag(tc.tag)
			if (err != nil) != tc.wantErr {
				t.Fatalf("ValidateReleaseTag(%q) error = %v, wantErr %v", tc.tag, err, tc.wantErr)
			}
		})
	}
}
```

Test comparison for equal versions, patch/minor/major ordering, numeric prerelease ordering, final greater than prerelease, malformed target error, and `dev` returning `comparable=false` without error.

- [ ] **Step 2: Write failing artifact matrix tests**

Require exact names for Linux amd64/arm64, Darwin mapped to `macos` amd64/arm64, and Windows amd64 with `.exe`, `.ps1`, and `.zip`. Reject Windows arm64, FreeBSD, malformed version tags, and repository strings outside `owner/name` format. Require API URLs for latest and encoded exact tags and asset URLs under fixed GitHub HTTPS origins.

- [ ] **Step 3: Run tests and verify they fail**

Run: `go test ./internal/update -run 'TestValidateReleaseTag|TestCompareReleaseTags|TestSelectArtifact|TestReleaseAPIURL|TestAssetURL' -count=1`

Expected: package/build failure because the new API does not exist.

- [ ] **Step 4: Implement strict parsing without a semver dependency**

Use these definitions:

```go
type parsedVersion struct {
	major      uint64
	minor      uint64
	patch      uint64
	prerelease []string
}

type Artifact struct {
	ArchiveName  string
	ChecksumName string
	PackageDir   string
	BinaryName   string
	HelperName   string
	InstallerName string
}
```

Parse only ASCII `v`-prefixed semantic versions, split prerelease identifiers on `.`, compare numeric identifiers numerically, compare nonnumeric identifiers lexically, and make final versions greater than prereleases. Reject build metadata because release assets and tags in this repository do not use it.

Map artifacts exactly:

```text
linux/amd64   -> linux, tar.gz, fleetpulse, update-helper.sh, install.sh
linux/arm64   -> linux, tar.gz, fleetpulse, update-helper.sh, install.sh
darwin/amd64  -> macos, tar.gz, fleetpulse, update-helper.sh, install.sh
darwin/arm64  -> macos, tar.gz, fleetpulse, update-helper.sh, install.sh
windows/amd64 -> windows, zip, fleetpulse.exe, update-helper.ps1, install.ps1
```

Return lowercase wrapped errors such as `select artifact for windows/arm64: unsupported target`.

- [ ] **Step 5: Run and format the package tests**

Run: `gofmt -w internal/update/version.go internal/update/version_test.go internal/update/artifact.go internal/update/artifact_test.go && go test ./internal/update -count=1`

Expected: PASS.

---

### Task 3: Bounded GitHub Client, Downloads, and Checksum Verification

**Files:**
- Create: `internal/update/client.go`
- Create: `internal/update/client_test.go`
- Create: `internal/update/checksum.go`
- Create: `internal/update/checksum_test.go`

**Interfaces:**
- Consumes: URL and tag helpers from Task 2.
- Produces: `type Release struct { Tag string }`
- Produces: `type Client struct { HTTPClient *http.Client; Repository string; Token string; MaxMetadataBytes int64; MaxAssetBytes int64; APIURL func(repository string, requestedVersion string) string }`
- Produces: `func (c Client) Resolve(ctx context.Context, requestedVersion string) (Release, error)`
- Produces: `func (c Client) Download(ctx context.Context, sourceURL string, destination string) error`
- Produces: `func VerifyChecksum(archivePath string, checksumPath string, expectedArchiveName string) error`

- [ ] **Step 1: Write failing release-client tests with `httptest.Server`**

Cover:

```go
func TestClientResolveLatestStable(t *testing.T)
func TestClientResolveExactVersion(t *testing.T)
func TestClientResolveRejectsUnexpectedTag(t *testing.T)
func TestClientResolveRejectsNonSuccessStatus(t *testing.T)
func TestClientResolveRejectsOversizedMetadata(t *testing.T)
func TestClientResolveRespectsCancellation(t *testing.T)
func TestClientSendsTokenWithoutLeakingItInErrors(t *testing.T)
func TestClientDownloadWritesBoundedAsset(t *testing.T)
func TestClientDownloadRemovesPartialDestination(t *testing.T)
```

The token test must assert the server receives `Authorization: Bearer secret-test-token`, force HTTP 500, and assert neither returned error nor any supplied output contains `secret-test-token`.

- [ ] **Step 2: Write failing checksum tests**

Use `t.TempDir()` and test one accepted GNU-style line:

```text
<64 lowercase hex characters>  fleetpulse-v1.2.3-linux-amd64.tar.gz
```

Reject uppercase/lowercase digest mismatch, malformed hex, multiple entries, an entry naming another archive, path separators in the recorded name, missing archive, and a valid checksum for altered bytes.

- [ ] **Step 3: Run tests and verify they fail**

Run: `go test ./internal/update -run 'TestClient|TestVerifyChecksum' -count=1`

Expected: compilation failure because `Client` and `VerifyChecksum` do not exist.

- [ ] **Step 4: Implement bounded HTTP behavior**

Use `http.NewRequestWithContext`, `Accept: application/vnd.github+json` for metadata, optional bearer authorization, `io.LimitReader(limit+1)`, and explicit response-status handling. `APIURL` is injectable for local tests and defaults to Task 2's fixed GitHub API URL builder. Defaults must be supplied by a constructor:

```go
func NewClient(httpClient *http.Client, repository string, token string) Client {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	return Client{
		HTTPClient:       httpClient,
		Repository:       repository,
		Token:            token,
		MaxMetadataBytes: 1 << 20,
		MaxAssetBytes:    256 << 20,
		APIURL:           ReleaseAPIURL,
	}
}
```

`Resolve` validates an explicitly requested tag before making a request and verifies the returned `tag_name` equals an exact requested tag. `Download` creates the destination with `0600`, closes and removes it after any request, size, copy, sync, or close failure.

- [ ] **Step 5: Implement exact checksum-file verification**

Read at most 4 KiB, require exactly one nonempty line and exactly `<digest><two spaces><expected base name>`, stream the archive through `sha256.New`, compare with `subtle.ConstantTimeCompare`, and wrap file errors with paths but never token values.

- [ ] **Step 6: Run focused and race tests**

Run: `gofmt -w internal/update/client.go internal/update/client_test.go internal/update/checksum.go internal/update/checksum_test.go && go test -race ./internal/update -run 'TestClient|TestVerifyChecksum' -count=1`

Expected: PASS.

---

### Task 4: Safe Archive Extraction and Staged Package Validation

**Files:**
- Create: `internal/update/extract.go`
- Create: `internal/update/extract_test.go`

**Interfaces:**
- Consumes: `Artifact` from Task 2.
- Produces: `type StagedPackage struct { Root string; BinaryPath string; HelperPath string; InstallerPath string }`
- Produces: `func ExtractPackage(archivePath string, destination string, artifact Artifact) (StagedPackage, error)`

- [ ] **Step 1: Write valid tar.gz and zip extraction tests**

Build archives in test code using `archive/tar`, `compress/gzip`, and `archive/zip`. Include only the expected package directory, executable, helper, and installer. Assert returned paths remain under the destination and Unix executable/helper modes contain at least `0500`.

- [ ] **Step 2: Write malicious archive tests**

Create separate table cases for:

```text
../outside
/package/../../outside
/absolute/path
C:\absolute\path
package/symlink-to-outside
package/device-entry
wrong-top-level/fleetpulse
package without expected binary
package without update helper
package without installer
uncompressed payload above 512 MiB
more than 128 archive entries
```

After each failure, assert no file exists outside `destination` and `destination` contains no executable helper.

- [ ] **Step 3: Run tests and verify they fail**

Run: `go test ./internal/update -run 'TestExtractPackage' -count=1`

Expected: compilation failure because `ExtractPackage` does not exist.

- [ ] **Step 4: Implement normalized, bounded extraction**

Use a shared validator that converts `\` to `/`, calls `path.Clean`, rejects absolute/volume paths, rejects `.`/`..` escapes, and requires every entry to begin with `artifact.PackageDir + "/"`. Reject tar link/device types and zip symlink modes. Limit regular files to 128 entries and 512 MiB total uncompressed bytes.

Write regular files with `0600` initially. After all entries succeed, require the expected binary/helper/installer to be regular files, then apply `0755` to Unix binary/helper/installer. On Windows retain normal writable file modes. Remove the destination tree on every error.

- [ ] **Step 5: Run extraction and full update-package tests**

Run: `gofmt -w internal/update/extract.go internal/update/extract_test.go && go test -race ./internal/update -count=1`

Expected: PASS.

---

### Task 5: Container, Service, Standalone, and Elevation Detection

**Files:**
- Create: `internal/update/detect.go`
- Create: `internal/update/detect_unix.go`
- Create: `internal/update/detect_windows.go`
- Create: `internal/update/detect_test.go`

**Interfaces:**
- Produces: `type Mode string` with `ModeDocker`, `ModeService`, and `ModeStandalone`.
- Produces: `type Installation struct { Mode Mode; TargetPath string; ServiceName string; NeedsElevation bool }`
- Produces: `type Probe struct { Exists func(string) bool; ReadFile func(string) ([]byte, error); Command func(context.Context, string, ...string) ([]byte, error); Writable func(string) bool }`
- Produces: `func DetectInstallation(ctx context.Context, goos string, executablePath string, probe Probe) (Installation, error)`
- Produces unexported, directly tested parsers: `parseSystemdExecStart`, `parseLaunchdProgram`, and `parseWindowsBinaryPath`.

- [ ] **Step 1: Write failing container-detection tests**

Require Docker classification for `/.dockerenv`, `/run/.containerenv`, and cgroup text containing `/docker/`, `/kubepods/`, or `/containerd/`. A cgroup read error when neither marker file exists must not classify the host as a container.

- [ ] **Step 2: Write failing service-path parser tests**

Use exact fixtures:

```text
systemd: { path=/usr/local/bin/fleetpulse ; argv[]=/usr/local/bin/fleetpulse serve -config /etc/fleetpulse/fleetpulse.json ; ignore_errors=no ; start_time=[n/a] ; stop_time=[n/a] ; pid=0 ; code=(null) ; status=0/0 }
launchd plist ProgramArguments[0]: /usr/local/bin/fleetpulse
Windows BINARY_PATH_NAME: "C:\Program Files\FleetPulse\fleetpulse.exe" serve -config "C:\ProgramData\FleetPulse\fleetpulse.json"
```

Reject missing executables, relative paths, malformed quotes, and a service target that does not resolve to the current executable.

- [ ] **Step 3: Write failing classification and elevation tests**

Require:

- matching systemd service -> `ModeService`, service `fleetpulse.service`;
- matching launchd plist -> `ModeService`, service `com.fleetpulse.agent`;
- matching Windows service -> `ModeService`, service `FleetPulse`;
- absent service -> `ModeStandalone` targeting resolved current executable;
- service using another binary -> standalone without touching that service;
- service manager query failure other than not-found -> error;
- unwritable Unix target or parent -> `NeedsElevation=true`;
- service mode -> `NeedsElevation=true`;
- writable standalone target -> `NeedsElevation=false`.

- [ ] **Step 4: Run tests and verify they fail**

Run: `go test ./internal/update -run 'TestDetectInstallation|TestParseSystemd|TestParseLaunchd|TestParseWindows' -count=1`

Expected: compilation failure because detection types and functions do not exist.

- [ ] **Step 5: Implement deterministic detection through injected probes**

Resolve the current executable with `filepath.EvalSymlinks` before any comparison. Use these platform probes:

```text
Linux: systemctl show fleetpulse.service --property=LoadState,ExecStart --value
macOS: read /Library/LaunchDaemons/com.fleetpulse.agent.plist and decode ProgramArguments with encoding/xml
Windows: sc.exe qc FleetPulse
```

Treat explicit service-not-found output/status as absence. Return all other command errors before downloading. Compare paths using `filepath.Clean`; compare case-insensitively on Windows only. Do not classify a nonmatching service as installer-managed.

- [ ] **Step 6: Run package tests**

Run: `gofmt -w internal/update/detect.go internal/update/detect_unix.go internal/update/detect_windows.go internal/update/detect_test.go && go test -race ./internal/update -count=1`

Expected: PASS.

---

### Task 6: Strict Apply Manifest and Platform Helper Launch

**Files:**
- Create: `internal/update/manifest.go`
- Create: `internal/update/manifest_test.go`
- Create: `internal/update/launch.go`
- Create: `internal/update/launch_test.go`

**Interfaces:**
- Consumes: `Installation`, `StagedPackage`, and selected release tag.
- Produces: `type ApplyManifest struct { ParentPID int; Version string; SourcePath string; TargetPath string; BackupPath string; Mode Mode; ServiceName string; InstallerPath string; ResultPath string; TempRoot string }`
- Produces: `func WriteManifest(path string, manifest ApplyManifest) error`
- Produces: `type Launcher struct { GOOS string; Command func(string, ...string) Command; Stdin io.Reader; Stdout io.Writer; Stderr io.Writer }`
- Produces: `type Command interface { SetStreams(io.Reader, io.Writer, io.Writer); Start() error }`
- Produces: `func NewExecCommand(name string, args ...string) Command`
- Produces: `func (l Launcher) Start(manifestPath string, helperPath string, needsElevation bool) error`

- [ ] **Step 1: Write failing manifest tests**

Require exact line order and tab separation:

```text
format\t1
parent_pid\t1234
version\tv1.2.3
source\t/tmp/stage/fleetpulse
target\t/usr/local/bin/fleetpulse
backup\t/usr/local/bin/fleetpulse.old
mode\tservice
service\tfleetpulse.service
installer\t/tmp/stage/install.sh
result\t/tmp/stage/update-result.txt
temp_root\t/tmp/stage
```

Assert file mode `0600`, reject zero/negative PID, malformed version, unknown mode, relative source/target/backup/installer/result/temp paths, target equal to backup, backup not equal to `target + ".old"`, paths outside `temp_root` for source/installer/result, and any field containing tab, carriage return, or newline. Assert a manifest created while `GITHUB_TOKEN=secret-test-token` contains no token.

- [ ] **Step 2: Write failing launch-command tests**

Inject a fake `Command` through the command factory that records executable, arguments, streams, and whether `Start` was called. Require:

```text
Linux elevated: sudo -- sh <helper> <manifest>
Linux direct: sh <helper> <manifest>
macOS elevated: sudo -- sh <helper> <manifest>
macOS direct: sh <helper> <manifest>
Windows: powershell.exe -NoProfile -ExecutionPolicy Bypass -File <helper> -ManifestPath <manifest>
```

Assert `Start` uses `Cmd.Start`, inherits stdout/stderr, does not wait, and reports start errors. Windows elevation retry belongs to the PowerShell helper, not the Go launcher.

- [ ] **Step 3: Run tests and verify they fail**

Run: `go test ./internal/update -run 'TestWriteManifest|TestLauncher' -count=1`

Expected: compilation failure because manifest and launch APIs do not exist.

- [ ] **Step 4: Implement manifest validation and atomic write**

Validate every field before creating the file. Write to a `0600` sibling temporary file, call `Sync`, close it, rename to the manifest path, and remove the temporary file after any error. Use a fixed ordered slice of key/value pairs and never use `fmt.Sprintf` to construct shell commands.

- [ ] **Step 5: Implement detached helper launch with attached output**

Wrap `*exec.Cmd` in a private adapter implementing `Command`, build argument slices exactly as tested, call `SetStreams` with `Launcher` fields, call `Start`, and return immediately. Pass `Stdin` to direct commands; Windows UAC retry is performed by the helper.

- [ ] **Step 6: Run focused and package tests**

Run: `gofmt -w internal/update/manifest.go internal/update/manifest_test.go internal/update/launch.go internal/update/launch_test.go && go test -race ./internal/update -count=1`

Expected: PASS.

---

### Task 7: Linux and macOS Apply Helpers with Rollback

**Files:**
- Create: `packaging/linux/update-helper.sh`
- Create: `packaging/macos/update-helper.sh`
- Create: `tests/update-helper-linux.sh`
- Create: `tests/update-helper-macos.sh`

**Interfaces:**
- Consumes: the ordered tab-delimited manifest from Task 6.
- Produces: helper result file containing exactly one terminal status line: `success <version>`, `rolled-back <reason>`, or `recovery-required <reason>`.
- Produces: process exit `0` only after install, version verification, and service start succeed; nonzero after rollback or recovery-required outcomes.

- [ ] **Step 1: Write Linux helper failure-first scenarios**

The test script creates temporary executable fixtures whose `version` command prints `FleetPulse <fixture-version>`. Add separate functions that execute the helper with a current `v1.0.0` target and staged `v1.1.0` source:

```text
standalone success retains fleetpulse.old at v1.0.0
standalone verification failure restores fleetpulse at v1.0.0
service success calls systemctl stop and start fleetpulse.service
service installer failure restores v1.0.0 and starts the old service
service start failure restores v1.0.0 and retries service start
rollback copy failure writes recovery-required with target, backup, and source paths
stale .old is removed only immediately before a new backup is created
manifest with an unknown or duplicated key is rejected before target changes
```

Put fake `systemctl`, `install`, and installer scripts first in `PATH`; no real service command may run.

- [ ] **Step 2: Write macOS helper failure-first scenarios**

Use the same standalone cases and launchd service cases with fake `launchctl` recording:

```text
launchctl bootout system /Library/LaunchDaemons/com.fleetpulse.agent.plist
launchctl bootstrap system /Library/LaunchDaemons/com.fleetpulse.agent.plist
```

Require quarantine clearing through a fake `xattr` after replacement and before version verification.

- [ ] **Step 3: Run helper tests and verify they fail**

Run: `bash tests/update-helper-linux.sh && bash tests/update-helper-macos.sh`

Expected: failure because helper scripts do not exist.

- [ ] **Step 4: Implement the Linux helper**

The helper must:

```text
set -eu
require exactly one manifest argument
parse exactly the Task 6 keys with tab-delimited read and no eval
reject duplicate, missing, or unknown keys
wait while kill -0 $parent_pid succeeds, with a 60-second limit
revalidate absolute source, target, backup, installer, result, and temp-root paths
require backup == target.old and source/installer/result under temp_root
stop fleetpulse.service only in matching service mode
remove stale backup, move target to backup, and set a backup-created flag
run START_SERVICE=false <installer> <source> in service mode
copy source to target and chmod 0755 in standalone mode
require first line of <target> version to equal FleetPulse <version>
start fleetpulse.service in service mode
write success and retain backup
restore backup and restart the old service after any post-backup failure
write recovery-required with all recovery paths if restoration fails
after success remove downloaded archives and staged executable payloads but retain the small manifest/result record; retain the full temp_root after rollback or recovery-required outcomes so staged recovery files remain available
```

Keep every path double-quoted. Use trap-based cleanup only for pre-backup failures; after backup creation route every error through one rollback function. Preserve the result file outside cleanup long enough for the invoking terminal or operator to read it.

- [ ] **Step 5: Implement the macOS helper**

Apply the same state machine with launchd commands, plist path `/Library/LaunchDaemons/com.fleetpulse.agent.plist`, and `xattr -d com.apple.quarantine "$target"` after installation. Do not use Bash-only syntax because the helper executes with `sh`.

- [ ] **Step 6: Run syntax and helper tests**

Run: `bash -n packaging/linux/update-helper.sh packaging/macos/update-helper.sh tests/update-helper-linux.sh tests/update-helper-macos.sh && bash tests/update-helper-linux.sh && bash tests/update-helper-macos.sh`

Expected: PASS without invoking real systemd or launchd.

---

### Task 8: Windows Apply Helper and Upgrade-Safe Installer

**Files:**
- Create: `packaging/windows/update-helper.ps1`
- Modify: `packaging/windows/install.ps1:11-45`
- Create: `tests/update-helper-windows.ps1`

**Interfaces:**
- Consumes: the same Task 6 manifest, with Windows absolute paths.
- Produces: the same result statuses and rollback guarantees as Unix helpers.
- Modifies installer behavior: an existing named service is stopped and reaches `STOPPED` before `Copy-Item` replaces its executable.

- [ ] **Step 1: Write failing installer-lock regression test**

In `tests/update-helper-windows.ps1`, place fake `sc.exe` and `Copy-Item` wrappers in an isolated fixture module or invoke installer logic through injected script-level command variables. Record event order and require:

```text
query FleetPulse
stop FleetPulse
wait for STOPPED
copy new fleetpulse.exe
configure/create FleetPulse
start FleetPulse only when -StartService is supplied
```

Also require no stop call when the service does not exist.

- [ ] **Step 2: Write failing Windows helper scenarios**

Use temporary `.cmd` fixture binaries that print `FleetPulse v1.0.0` or `FleetPulse v1.1.0` for `version`. Cover standalone success, post-copy verification rollback, service success with fake `sc.exe`, service-start rollback, rollback failure/result contents, malformed manifest rejection, and an `UnauthorizedAccessException` path that records a `Start-Process -Verb RunAs` relaunch with `-Elevated`.

- [ ] **Step 3: Run PowerShell tests and verify they fail**

Run: `pwsh -NoProfile -File tests/update-helper-windows.ps1`

Expected: failure because the helper and installer behavior do not yet exist.

- [ ] **Step 4: Make the Windows installer stop before copy**

Before `Copy-Item`, query the configured service. When present, call `sc.exe stop`, poll `sc.exe query` for up to 30 seconds, and fail before copy unless state is `STOPPED`. Preserve current create/configuration and optional startup behavior after copy.

- [ ] **Step 5: Implement the Windows helper state machine**

Declare:

```powershell
param(
  [Parameter(Mandatory = $true)]
  [string]$ManifestPath,
  [switch]$Elevated
)
```

Parse each line with `Split("`t", 2)`, reject duplicate/unknown/missing keys, wait up to 60 seconds for the parent PID, stop service mode, replace with `.old`, invoke `install.ps1` without `-StartService` in service mode, run `& $TargetPath version`, require first output line `FleetPulse $Version`, and start the service. Catch unauthorized replacement before backup mutation and relaunch once with `Start-Process powershell.exe -Verb RunAs -ArgumentList @(..., '-Elevated')`. After backup creation, never elevate or retry in place; restore first.

Write result files with UTF-8 without a byte-order mark. Include source, target, and backup paths for `recovery-required`. After success remove downloaded archives and staged executable payloads but retain the small manifest/result record; retain rollback and recovery-required roots for diagnostics and manual recovery.

- [ ] **Step 6: Run parser and helper tests**

Run:

```powershell
[scriptblock]::Create((Get-Content packaging/windows/install.ps1 -Raw)) | Out-Null
[scriptblock]::Create((Get-Content packaging/windows/update-helper.ps1 -Raw)) | Out-Null
pwsh -NoProfile -File tests/update-helper-windows.ps1
```

Expected: PASS.

---

### Task 9: Update Manager and CLI Orchestration

**Files:**
- Create: `internal/update/manager.go`
- Create: `internal/update/manager_test.go`
- Modify: `cmd/fleetpulse/main.go:32-54`
- Modify: `cmd/fleetpulse/main_test.go`

**Interfaces:**
- Consumes: all Task 2-8 Go APIs.
- Produces: `type Request struct { CurrentVersion string; CurrentCommit string; GOOS string; GOARCH string; RequestedVersion string; ExecutablePath string }`
- Produces: `type Inspection struct { Request Request; Release Release; Artifact Artifact; Installation Installation; AlreadyCurrent bool; Comparable bool }`
- Produces: `type Prepared struct { Inspection Inspection; Staged StagedPackage; ManifestPath string }`
- Produces: `type Manager struct { Client Client; Probe Probe; Launcher Launcher; TempBase string; PID func() int; AssetURL func(repository string, version string, name string) string }`
- Produces: `func (m Manager) Inspect(ctx context.Context, request Request) (Inspection, error)`
- Produces: `func (m Manager) Stage(ctx context.Context, inspection Inspection) (Prepared, error)`
- Produces: `func (m Manager) Launch(prepared Prepared) error`
- Produces CLI seam: `type updateOperations interface { Inspect(context.Context, update.Request) (update.Inspection, error); Stage(context.Context, update.Inspection) (update.Prepared, error); Launch(update.Prepared) error }`

- [ ] **Step 1: Write failing manager integration tests**

Use `httptest.Server`, temporary tar/zip fixtures, and the injected `Manager.AssetURL` function to point release assets at the fixture server while production uses Task 2's fixed GitHub URLs. Cover:

```text
latest stable inspection without asset download
exact prerelease inspection
already-current inspection
newer and explicitly older target selection
unsupported platform before download
Docker rejection before download
stage downloads archive then checksum, verifies, extracts, and writes manifest
checksum mismatch removes the entire temporary root
extract failure removes the entire temporary root
launch starts only the verified helper and retains temporary root for helper cleanup
GITHUB_TOKEN absent from manifest and returned errors
```

Assert `Inspect` does not request archive/checksum URLs and `Stage` does not run after `AlreadyCurrent=true`.

- [ ] **Step 2: Write failing CLI update tests through `runWithDependencies`**

Introduce test fakes and cover exact outcomes:

```go
func TestRunUpdatePrintsVersionsAndPromptsBeforeStage(t *testing.T)
func TestRunUpdateYesSkipsPrompt(t *testing.T)
func TestRunUpdateDeclineExitsWithoutStaging(t *testing.T)
func TestRunUpdateEOFExitsWithoutStaging(t *testing.T)
func TestRunUpdateAlreadyCurrentSkipsPrompt(t *testing.T)
func TestRunUpdateDevelopmentBuildExplainsComparison(t *testing.T)
func TestRunUpdateRejectsMalformedVersionAsUsageError(t *testing.T)
func TestRunUpdateInspectFailureIsOperationalError(t *testing.T)
func TestRunUpdateStageFailureDoesNotLaunch(t *testing.T)
func TestRunUpdateLaunchFailureIsOperationalError(t *testing.T)
```

For the successful interactive case, assert output order includes:

```text
Current: v1.0.0 (commit-old)
Latest: v1.1.0
Platform: linux/amd64
Installation: standalone
Target: <temporary target>
Proceed with update? [y/N]
Downloaded release archive
Verified SHA-256 checksum
Prepared FleetPulse v1.1.0
Update helper started; waiting for this process to exit
```

- [ ] **Step 3: Run focused tests and verify they fail**

Run: `go test ./internal/update ./cmd/fleetpulse -run 'TestManager|TestRunUpdate' -count=1`

Expected: compilation failure because manager and CLI update APIs do not exist.

- [ ] **Step 4: Implement manager inspection**

`Inspect` must validate requested version, select supported artifact, resolve the release, compare versions, resolve the executable, detect installation, and return immutable inspection data. Return Docker guidance as an operational error containing `Docker deployments must be updated by pulling and redeploying the FleetPulse image`.

Do not reject an explicitly selected older semantic version; it is a valid rollback target after confirmation. Mark only exact equality as `AlreadyCurrent`.

- [ ] **Step 5: Implement verified staging and manifest generation**

Create a `0700` temporary root beneath `TempBase`, derive asset/checksum URLs through `Manager.AssetURL` (defaulting to Task 2's fixed HTTPS GitHub URL function), download both into that root, call `VerifyChecksum`, extract into `root/package`, and write `root/apply.manifest`. Set result to `root/update-result.txt`, backup to `installation.TargetPath + ".old"`, parent PID from `PID`, and installer/helper/source paths only from `StagedPackage`.

Use named-return cleanup so every pre-launch error removes the complete root. After `Launch` succeeds, transfer cleanup ownership to the helper. The helper removes downloaded archives and staged executable payloads after success while retaining the small manifest/result record; rollback and recovery-required outcomes retain all staged recovery files.

- [ ] **Step 6: Add dependency-aware CLI dispatch without changing existing callers**

Keep:

```go
func run(args []string, stdout io.Writer, stderr io.Writer) int
```

and delegate to:

```go
type commandDependencies struct {
	stdin         io.Reader
	build         buildInfo
	updates       updateOperations
	executablePath string
}

func runWithDependencies(args []string, stdout io.Writer, stderr io.Writer, deps commandDependencies) int
```

Construct dependencies lazily only for the `update` dispatch path so existing `serve`, `token`, `diagnose`, `config`, and `version` commands do not resolve services or require update wiring. The production update dependency builder creates an HTTP client with a 30-second timeout, reads `GITHUB_TOKEN`, resolves `os.Executable`, uses `update.NewExecCommand`, and wires real probe/launcher functions. Existing command behavior remains unchanged.

Parse `update` with `flag.NewFlagSet` and only:

```text
-version string
-yes bool
```

Accept case-insensitive `y` or `yes`; every other line and EOF decline successfully. Print the current build, selected release, platform, mode, and target before confirmation. Print stage milestones only after each stage succeeds. Return `2` for flag/tag errors and `1` for release, detection, network, checksum, extraction, manifest, or launch failures.

- [ ] **Step 7: Run CLI, package, and race tests**

Run: `gofmt -w cmd/fleetpulse/main.go cmd/fleetpulse/main_test.go internal/update/manager.go internal/update/manager_test.go && go test -race ./internal/update ./cmd/fleetpulse -count=1`

Expected: PASS.

---

### Task 10: Release Packaging, CI Validation, and Operator Documentation

**Files:**
- Modify: `scripts/build-release-artifact.sh:35-44`
- Modify: `tests/release-artifact-layout.sh:32-87`
- Modify: `.github/workflows/ci.yml:103-133`
- Modify: `.github/workflows/release.yml:102-132`
- Modify: `README.md:126-169`
- Modify: `docs/CLI_REFERENCE.md`
- Modify: `docs/UPGRADE_ROLLBACK.md`
- Modify: `docs/RELEASE.md`

**Interfaces:**
- Consumes: helper filenames from Task 2 and packaging files from Tasks 7-8.
- Produces: every release archive contains exactly one matching update helper at its package root.

- [ ] **Step 1: Extend the release-layout test first**

Require:

```bash
require_entry "$contents" "$package/update-helper.sh"
```

for Unix and:

```bash
require_entry "$contents" "$package/update-helper.ps1"
```

for Windows. Add rejected nested-helper prefixes so helpers cannot accidentally remain under `packaging/<os>/`.

- [ ] **Step 2: Run layout test and verify it fails**

Run: `bash tests/release-artifact-layout.sh`

Expected: FAIL with `archive missing expected entry` for the update helper.

- [ ] **Step 3: Package platform helpers**

The existing `cp packaging/<os>/* "$package_dir/"` copies helpers automatically; retain it and add explicit post-copy assertions in `scripts/build-release-artifact.sh`:

```bash
case "$ARTIFACT_OS" in
  linux | macos)
    test -x "$package_dir/update-helper.sh"
    ;;
  windows)
    test -f "$package_dir/update-helper.ps1"
    ;;
esac
```

Ensure Unix helper source files are executable in the repository.

- [ ] **Step 4: Add helper parser and behavior checks to CI and release workflows**

Add Unix helper scripts to `bash -n`. Add Windows helper to PowerShell parser checks. Run Linux/macOS helper fixture tests in the packaging job and `pwsh -NoProfile -File tests/update-helper-windows.ps1` in the PowerShell step. Keep all existing checks.

- [ ] **Step 5: Document exact command and recovery behavior**

Add these examples:

```text
fleetpulse version
fleetpulse update
fleetpulse update --version v1.2.3
fleetpulse update --yes
```

Document stable default lookup, exact prerelease tags only via `--version`, confirmation, current/latest/commit/platform display, service versus standalone replacement, elevation, checksum validation, retained `.old`, automatic rollback, recovery-required paths, supported target matrix, Docker Compose pull/redeploy commands, and the fact that older releases without `update` must rerun the bootstrap installer.

- [ ] **Step 6: Run packaging and documentation-sensitive tests**

Run:

```bash
bash -n install.sh scripts/*.sh packaging/linux/*.sh packaging/macos/*.sh tests/*.sh
bash tests/release-artifact-layout.sh
bash tests/release-version.sh
bash tests/linux-install-migrates-bind-config.sh
bash tests/macos-install-clears-quarantine.sh
bash tests/github-install-latest.sh
bash tests/github-install-prerelease.sh
bash tests/update-helper-linux.sh
bash tests/update-helper-macos.sh
pwsh -NoProfile -Command '[scriptblock]::Create((Get-Content packaging/windows/install.ps1 -Raw)) | Out-Null; [scriptblock]::Create((Get-Content packaging/windows/update-helper.ps1 -Raw)) | Out-Null'
pwsh -NoProfile -File tests/update-helper-windows.ps1
```

Expected: PASS.

---

### Task 11: Full Verification and Cross-Platform Build Gate

**Files:**
- Modify only files required to fix failures attributable to Tasks 1-10.

**Interfaces:**
- Consumes: complete implementation.
- Produces: reproducible evidence that formatting, vetting, race tests, coverage tests, scripts, and all supported cross-builds pass.

- [ ] **Step 1: Format and verify no generated drift**

Run: `gofmt -w cmd/fleetpulse internal/update && test -z "$(gofmt -l .)"`

Expected: no output and exit 0.

- [ ] **Step 2: Run Go static and test verification**

Run:

```bash
go vet ./...
go test -race ./...
go test -cover ./...
go build ./...
```

Expected: every command exits 0; no data races; coverage output includes `internal/update`.

- [ ] **Step 3: Cross-build all supported native binaries**

Run:

```bash
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o /tmp/fleetpulse-linux-amd64 ./cmd/fleetpulse
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -o /tmp/fleetpulse-linux-arm64 ./cmd/fleetpulse
CGO_ENABLED=0 GOOS=darwin GOARCH=amd64 go build -o /tmp/fleetpulse-macos-amd64 ./cmd/fleetpulse
CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -o /tmp/fleetpulse-macos-arm64 ./cmd/fleetpulse
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -o /tmp/fleetpulse-windows-amd64.exe ./cmd/fleetpulse
```

Expected: all five binaries build successfully.

- [ ] **Step 4: Run the complete repository script suite**

Run:

```bash
bash tests/release-artifact-layout.sh
bash tests/release-version.sh
bash tests/linux-install-migrates-bind-config.sh
bash tests/macos-install-clears-quarantine.sh
bash tests/github-install-latest.sh
bash tests/github-install-prerelease.sh
bash tests/docker-release-variants.sh
bash tests/github-actions-warnings.sh
bash tests/update-helper-linux.sh
bash tests/update-helper-macos.sh
pwsh -NoProfile -File tests/update-helper-windows.ps1
```

Expected: PASS.

- [ ] **Step 5: Inspect final status and diff without committing**

Run: `git status --short && git diff --check && git diff --stat`

Expected: only spec, plan, implementation, tests, packaging, workflow, and documentation files listed by this plan; no secrets, generated release archives, temporary binaries, or result manifests.

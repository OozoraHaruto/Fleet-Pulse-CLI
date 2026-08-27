# FleetPulse Self-Update and Version Command Design

## Scope

Add human-readable `fleetpulse version` and `fleetpulse update` commands. The updater supports Linux, macOS, and Windows; stable releases by default; an explicitly selected version; interactive confirmation; unattended confirmation; installer-managed services; standalone binaries; SHA-256 verification; one-binary backup; post-install verification; and automatic rollback.

Docker installations do not self-update. They return instructions to update the container image through Docker.

JSON output, background update checks, prerelease channels, package-manager integration, release signatures beyond the existing SHA-256 assets, and automatic scheduled updates are outside this change.

## Command Interface

### Version

```text
fleetpulse version

FleetPulse v0.2.0
Commit: 0123456789abcdef
Platform: linux/amd64
```

The command exits successfully for development builds and prints their linked values, such as `dev` and `unknown`. Output is human-readable only.

### Update

```text
fleetpulse update
fleetpulse update --version v0.2.0
fleetpulse update --yes
fleetpulse update --version v0.2.0 --yes
```

`update` prints:

- the running version and commit;
- the detected OS and architecture;
- the selected release version;
- whether the executable is installer-managed or standalone;
- the target executable path;
- each completed stage: download, checksum verification, installation, verification, service restart, or rollback.

Without `--version`, the command selects GitHub's latest stable release. `--version` accepts an exact `vMAJOR.MINOR.PATCH` release or an exact prerelease tag. The command rejects malformed tags before making a download request.

Without `--yes`, the command asks for confirmation immediately before downloading. A negative answer or end-of-input exits successfully without changing the installation. `--yes` is suitable for unattended execution.

If the selected version equals the current version, the command reports that FleetPulse is already current and exits successfully without asking for confirmation. If the current build is `dev` or otherwise not semantic-versioned, the command may update after clearly reporting that it cannot compare the development version to the selected release.

## Architecture

### CLI wiring

`cmd/fleetpulse` registers `version` and `update` alongside the existing manually dispatched commands. `version` formats the existing linker-provided `version` and `commit` values plus `runtime.GOOS` and `runtime.GOARCH`.

`update` parses only update-specific flags and delegates network, release, archive, and installation preparation to `internal/update`. The command retains responsibility for terminal prompts and user-facing output so the package remains independently testable.

### Update package

`internal/update` contains small units with explicit responsibilities:

- release client: resolves stable or exact GitHub releases;
- platform selector: maps Go OS/architecture values to FleetPulse artifact names;
- version parser/comparator: validates release tags and decides whether an update is needed;
- downloader: retrieves bounded release metadata, archive, and checksum files with context and timeouts;
- checksum verifier: parses the checksum asset and validates the archive before extraction;
- archive extractor: safely extracts `.tar.gz` on Linux/macOS and `.zip` on Windows;
- installation detector: classifies Docker, installer-managed service, or standalone execution;
- update coordinator: prepares a manifest and launches the platform helper.

The package receives its HTTP client, input metadata, and process-launch functions from the caller or narrow function fields. Tests therefore use local HTTP servers and temporary directories rather than live GitHub or real service managers.

### Platform helpers

Each release archive includes a platform-specific update helper next to the existing installer files:

- Linux: POSIX shell helper;
- macOS: POSIX shell helper;
- Windows: PowerShell helper.

The verified archive is the trust boundary for both the new executable and helper. The Go process writes a permission-restricted manifest describing the parent PID, selected version, source binary, target binary, backup path, installation mode, and service identity. The helper receives the manifest path instead of interpolated shell arguments.

The helper waits for the invoking FleetPulse process to exit before replacing the executable. This is mandatory on Windows and gives all platforms one consistent flow. When administrative access is needed, Linux/macOS launch the helper through `sudo`; Windows launches PowerShell with UAC elevation. If elevation is declined or unavailable, the target remains unchanged.

Installer-managed mode reuses the packaged service installation definitions and lifecycle behavior. The helper backs up the executable first, stops the detected service, invokes the installer with service startup disabled, verifies the installed binary, and then starts the service. The Windows installer is adjusted to stop an existing service before copying its executable so upgrades do not attempt to overwrite a running Windows binary.

Standalone mode replaces the resolved current executable path without creating or modifying a service. It preserves executable permissions on Unix and does not restart unrelated processes.

## Installation Detection

The coordinator first rejects container execution using established container markers such as `/.dockerenv` and Linux control-group metadata. The message directs users to pull and redeploy the FleetPulse image.

For host installations, platform adapters inspect the known FleetPulse service identity:

- Linux: `fleetpulse.service` through systemd;
- macOS: `com.fleetpulse.agent` through launchd and its installed plist;
- Windows: `FleetPulse` through the Service Control Manager.

A deployment is installer-managed only when the discovered service executable resolves to the currently running executable. A service with another executable path is left untouched and the command treats the current binary as standalone. Service inspection failures return an error before download rather than guessing.

The target path comes from the resolved current executable in standalone mode and from the discovered service definition in installer-managed mode. Symlink resolution and path validation happen before confirmation, and the command prints the final target path.

## Release and Artifact Resolution

The official release repository is `OozoraHaruto/Fleet-Pulse-CLI`, matching the existing bootstrap installer and release assets. Repository identity is held in one constant so CLI banners, documentation, and release lookup cannot silently diverge.

Stable lookup uses GitHub's latest-release endpoint. Exact lookup uses the endpoint for the requested tag. Anonymous requests are the default; `GITHUB_TOKEN`, when present, is sent as a bearer token and is never printed.

Artifact names follow the existing release convention:

```text
fleetpulse-<version>-linux-<arch>.tar.gz
fleetpulse-<version>-macos-<arch>.tar.gz
fleetpulse-<version>-windows-<arch>.zip
```

Supported targets remain Linux `amd64`/`arm64`, macOS `amd64`/`arm64`, and Windows `amd64`. Unsupported combinations fail before confirmation and download.

Downloads use fixed HTTPS GitHub URLs derived from the validated repository, release tag, platform, and architecture rather than accepting arbitrary URLs from release metadata. Requests use context cancellation, explicit timeouts, response status checks, and size limits. Temporary files are private to the current user and removed after a failed preparation or after the helper finishes.

## Verification and Safe Extraction

The updater downloads the archive and its matching `.sha256` asset. It accepts only a valid SHA-256 entry naming the expected archive, computes the archive digest, and compares it before extraction.

Extraction rejects absolute paths, parent traversal, links escaping the extraction root, unexpected device entries, and files outside the expected top-level package directory. It verifies that the package contains the expected FleetPulse executable and platform helper before launching anything.

The updater does not execute an unverified archive or use a checksum supplied inside that same archive.

## Apply, Verification, and Rollback

The platform helper performs these ordered steps:

1. wait for the parent FleetPulse process to exit;
2. revalidate manifest paths and the staged files;
3. stop the FleetPulse service when installer-managed;
4. remove any stale `.old` backup only after all preparation checks pass;
5. move the current target to `<target>.old`;
6. install the staged executable, using the packaged installer in service mode or direct replacement in standalone mode;
7. run the installed target's `version` command and require the selected version;
8. start or restart the service when installer-managed;
9. report success and retain one `.old` binary.

If installation, version verification, or service startup fails after backup creation, the helper removes the failed target, restores `<target>.old`, and restarts the previous service version when applicable. A successful rollback returns failure and prints both the original update failure and confirmation that the old version was restored. If rollback itself fails, the helper leaves all recoverable files in place and prints exact target, backup, and staged paths for manual recovery.

Service startup verification uses the platform service manager's successful start/status result. It does not call the authenticated FleetPulse API because updater operation must not require or expose bearer-token state.

## Process and Exit Behavior

Preparation failures occur synchronously in `fleetpulse update` and use nonzero exit status without modifying the installation. After the helper starts successfully, the parent reports that installation is continuing and exits so replacement can proceed.

The helper remains attached to the invoking terminal where the platform permits it and prints final status. On Windows, UAC may place elevated output in a separate PowerShell window; the helper also writes a short result file in the private temporary directory so failures retain a recovery record.

The command uses these semantic outcomes:

- success: already current, user declined, or update applied and verified;
- failure: invalid arguments, release/network/checksum/extraction failure, elevation failure, apply failure, rollback-triggering verification failure, or unsupported environment.

Exact numeric exit codes remain consistent with the existing CLI convention: `2` for command-line usage errors and `1` for operational errors.

## Packaging and Documentation

Release artifact construction includes the update helper for each platform and continues producing external SHA-256 files. Existing installer files remain available for initial installation and installer-managed update reuse.

Documentation changes cover:

- `version` and `update` syntax and output;
- stable versus exact-version selection;
- confirmation and `--yes` automation;
- elevation behavior;
- service and standalone behavior;
- Docker's image-based update path;
- retained `.old` rollback binary and manual recovery;
- supported OS/architecture combinations.

## Testing

All new or modified Go behavior is test-driven and ships with tests.

Unit tests cover:

- version output for release and development builds;
- release-tag validation and semantic comparison;
- stable and exact release API parsing;
- OS/architecture artifact selection;
- unsupported targets;
- HTTP status, timeout, cancellation, and size-limit failures;
- checksum parsing, mismatch, and expected-filename enforcement;
- safe extraction and traversal rejection for tar and zip archives;
- Docker, service, and standalone classification;
- confirmation acceptance, rejection, and end-of-input;
- already-current and development-build decisions;
- manifest construction and redaction of authentication values;
- helper launch and elevation decisions.

Integration tests use local HTTP fixtures and temporary release archives to exercise resolution through verified staging without accessing GitHub. Platform helper tests run against temporary targets and fake service-manager commands, validating success, backup retention, post-install version failure, rollback, service restart failure, and rollback failure. They do not stop, create, or alter real host services.

Installer and helper scripts receive syntax checks on every platform where the corresponding parser is available. Release tests assert that every supported archive contains its executable, installer files, and update helper.

Final verification runs:

```text
gofmt -l .
go vet ./...
go test -race ./...
go test -cover ./...
go build ./...
```

Existing shell, release-version, installer, and workflow checks also run unchanged.

## Compatibility and Rollout

The first release containing this functionality can update itself to later compatible releases. Older FleetPulse versions that do not contain `update` continue using the bootstrap installer. Every target release used by self-update must include its platform helper and the expected package layout; missing helper assets cause a preparation failure with no installation changes.

No configuration, token state, API schema, or telemetry behavior changes. Installer-managed updates preserve existing configuration and token files, while standalone updates touch only the executable and its `.old` backup.

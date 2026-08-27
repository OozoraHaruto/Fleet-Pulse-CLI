# FleetPulse Upgrade and Rollback Guide

## Upgrade

Installers overwrite the binary and service definition, then restart the service when requested. They preserve config and token files by default.

### Self-update

Releases after the introduction of `update` include a platform apply helper inside the release archive. Update an existing installation with:

```sh
fleetpulse update
```

This:

- Resolves the latest stable release for the current platform from `OozoraHaruto/Fleet-Pulse-CLI`.
- Prints the current build (`Current: v1.0.0 (commit)`), the selected release (`Latest: v1.2.3`), platform, installation mode (service or standalone), and target path.
- Prompts `Proceed with update? [y/N]`; enter `y` or `yes` to continue, anything else or end of input declines cleanly.
- Downloads the release archive and checksum into a private staging directory, verifies the SHA-256 checksum, extracts the package, and writes an apply manifest.
- Starts the apply helper, which waits for this process to exit, then replaces the binary and restarts the service when installed as a service.

Install an exact version, including prereleases:

```sh
fleetpulse update --version v1.2.3
fleetpulse update --version v1.3.0-rc.1
```

Skip the confirmation prompt:

```sh
fleetpulse update --yes
```

`update` uses the `GITHUB_TOKEN` environment variable when set for authenticated release lookups.

### Update behavior

- Stable lookup: omitting `--version` resolves the latest stable release.
- Exact tags: prereleases and older releases are only installable by exact `--version`, so an explicit older tag is a supported rollback target.
- Confirmation: the interactive prompt is shown before anything is downloaded.
- Service versus standalone: a detected systemd, launchd, or Windows service is stopped before replacement and restarted after; a standalone install is replaced in place.
- Elevation: when the current user cannot replace the target, `update` launches the helper elevated.
- Checksum: the archive is verified against the `.sha256` asset before extraction.
- Retained backup: the previous binary is preserved at `<target>.old` until the replacement is verified.
- Automatic rollback: if version verification, service restart, or result publication fails, the helper restores the previous binary from `<target>.old` and restarts the old service.
- Recovery required: if rollback itself cannot complete (for example a failed restore), the helper writes `recovery-required` with the target, backup, and source paths so an operator can restore manually.

### Older releases

Releases built before `update` existed do not contain an apply helper. To move between those, rerun the bootstrap installer:

```sh
curl -fsSL https://raw.githubusercontent.com/OozoraHaruto/Fleet-Pulse-CLI/main/install.sh | sh
```

## Docker

Docker deployments must be updated by pulling and redeploying the FleetPulse image. `update` refuses in-place updates and prints this guidance. Replace the image while preserving mounted config and state volumes:

```sh
docker compose -f deploy/docker-compose.yml pull
docker compose -f deploy/docker-compose.yml up -d
```

## Rollback

For native installs, roll back by re-running an update to the previous exact version:

```sh
fleetpulse update --version v1.1.0
```

or reinstall the previous binary with the bootstrap installer using the same config and state paths. Because token state is preserved, clients do not need new credentials after rollback.

## Purge

Only use purge options when intentionally deleting FleetPulse state:

- Linux/macOS: `PURGE=true`
- Windows: `-Purge`
- Docker: delete the named volumes

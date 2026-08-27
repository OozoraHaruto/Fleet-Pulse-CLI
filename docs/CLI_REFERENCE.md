# FleetPulse CLI Reference

## Version

```sh
fleetpulse version
```

Prints the current build, commit, and platform.

## Update

```sh
fleetpulse update
fleetpulse update --version v1.2.3
fleetpulse update --yes
```

By default `update` resolves the latest stable GitHub release for the current platform, prints the current and target versions, prompts for confirmation, downloads and verifies the archive, prepares the replacement, and starts the platform apply helper. The helper waits for the parent process to exit, replaces the binary, and restarts the service when installed as a service.

Important flags:

- `-version`: exact release tag to install, including prereleases such as `v1.3.0-rc.1`. Omit for the latest stable release.
- `-yes`: confirm the update without prompting. Decline behavior (any other line or end of input) cancels cleanly.

Exit codes:

- `0`: success or clean decline.
- `1`: operational failure (release lookup, detection, network, checksum, extraction, manifest, or launch).
- `2`: usage error (unknown flag, malformed version, or unexpected positional argument).

Docker deployments cannot be updated in place; `update` prints guidance to pull and redeploy the image instead.

## Serve

```sh
fleetpulse serve
```

By default, `serve` binds to `0.0.0.0:35338` with bearer authentication enabled.

Important flags:

- `-config`: JSON config file path.
- `-addr`: bind address and port.
- `-auth`: enable bearer-token authentication.
- `-token-file`: token file path.
- `-cache-ttl`: snapshot cache TTL.
- `-collector-timeout`: collector timeout.
- `-deployment-target`: diagnostic target override.

## Token

```sh
fleetpulse token show -token-file /var/lib/fleetpulse/token
fleetpulse token rotate -token-file /var/lib/fleetpulse/token
```

`show` prints the current token. `rotate` replaces it and prints the new token once.

## Diagnostics

```sh
fleetpulse diagnose -config /etc/fleetpulse/fleetpulse.json
```

Diagnostics include config paths, bind safety, collector settings, and token-file presence. They do not print token values.

## Config

```sh
fleetpulse config show -config /etc/fleetpulse/fleetpulse.json
```

This prints the effective configuration after file and environment handling.

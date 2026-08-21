# FleetPulse Permissions Guide

FleetPulse is read-only. Native services should run with the lowest practical privileges.

## Linux

The systemd unit runs as the `fleetpulse` user, uses `NoNewPrivileges=true`, protects home directories, and grants write access only to FleetPulse state/log paths. CPU temperature requires readable CPU sensor entries under `/sys/class/hwmon` or `/sys/class/thermal`.

## macOS

The launch daemon runs the installed binary with config and token state under `/Library/Application Support/FleetPulse`. CPU temperature collection uses `powermetrics` and is available only when FleetPulse runs as root.

## Windows

The service runs with the account selected by Windows service configuration. Restrict access to `ProgramData\FleetPulse` to administrators and the service identity. CPU temperature depends on firmware exposing the ACPI thermal-zone CIM provider to that account.

## Docker

The container runs as an unprivileged user. Host-level disk, GPU, hardware health, and CPU temperature visibility may require extra mounts, device mappings, or capabilities. CPU temperature requires host `/sys` sensor paths to be mounted read-only into the container. Missing permission is reported as unavailable rather than crashing the API.

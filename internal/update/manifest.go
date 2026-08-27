package update

import (
	"fmt"
	"path"
	"runtime"
	"strconv"
	"strings"
)

type ApplyManifest struct {
	TargetOS      string
	ParentPID     int
	Version       string
	SourcePath    string
	TargetPath    string
	BackupPath    string
	Mode          Mode
	ServiceName   string
	InstallerPath string
	ResultPath    string
	TempRoot      string
}

type manifestEntry struct {
	key   string
	value string
}

type manifestPathStyle int

const (
	manifestPathUnix manifestPathStyle = iota
	manifestPathWindows
)

func WriteManifest(name string, manifest ApplyManifest) error {
	if manifest.TargetOS != runtime.GOOS {
		return fmt.Errorf("write manifest: target operating system %q does not match runtime %q", manifest.TargetOS, runtime.GOOS)
	}
	entries, style, err := validateManifest(manifest)
	if err != nil {
		return fmt.Errorf("write manifest: %w", err)
	}
	if err := validateManifestService(runtime.GOOS, manifest.Mode, manifest.ServiceName); err != nil {
		return fmt.Errorf("write manifest: %w", err)
	}
	if err := validateManifestOutput(name, manifest.TempRoot, style); err != nil {
		return fmt.Errorf("write manifest: %w", err)
	}
	root, err := validateAndOpenStagedFilesystem(manifest, style)
	if err != nil {
		return fmt.Errorf("write manifest: %w", err)
	}
	return writeManifestAtomic(name, root, entries)
}

func validateManifest(manifest ApplyManifest) ([]manifestEntry, manifestPathStyle, error) {
	entries := []manifestEntry{
		{key: "format", value: "1"},
		{key: "parent_pid", value: strconv.Itoa(manifest.ParentPID)},
		{key: "version", value: manifest.Version},
		{key: "source", value: manifest.SourcePath},
		{key: "target", value: manifest.TargetPath},
		{key: "backup", value: manifest.BackupPath},
		{key: "mode", value: string(manifest.Mode)},
		{key: "service", value: manifest.ServiceName},
		{key: "installer", value: manifest.InstallerPath},
		{key: "result", value: manifest.ResultPath},
		{key: "temp_root", value: manifest.TempRoot},
	}
	for _, field := range append(entries, manifestEntry{key: "target_os", value: manifest.TargetOS}) {
		if strings.ContainsAny(field.value, "\t\r\n") {
			return nil, manifestPathUnix, fmt.Errorf("field %q contains a control character", field.key)
		}
	}
	if manifest.ParentPID <= 0 {
		return nil, manifestPathUnix, fmt.Errorf("parent PID must be positive")
	}
	if err := ValidateReleaseTag(manifest.Version); err != nil {
		return nil, manifestPathUnix, err
	}
	if err := validateManifestService(manifest.TargetOS, manifest.Mode, manifest.ServiceName); err != nil {
		return nil, manifestPathUnix, err
	}
	paths := []struct {
		name  string
		value string
	}{
		{name: "source", value: manifest.SourcePath},
		{name: "target", value: manifest.TargetPath},
		{name: "backup", value: manifest.BackupPath},
		{name: "installer", value: manifest.InstallerPath},
		{name: "result", value: manifest.ResultPath},
		{name: "temp_root", value: manifest.TempRoot},
	}
	var style manifestPathStyle
	for index, field := range paths {
		fieldStyle, err := validateManifestPath(field.value)
		if err != nil {
			return nil, manifestPathUnix, fmt.Errorf("%s path %q: %w", field.name, field.value, err)
		}
		if index == 0 {
			style = fieldStyle
		} else if fieldStyle != style {
			return nil, manifestPathUnix, fmt.Errorf("%s path %q uses a different path style", field.name, field.value)
		}
	}
	if !equalManifestPath(style, manifest.BackupPath, manifest.TargetPath+".old") {
		return nil, manifestPathUnix, fmt.Errorf("backup path must equal target path plus .old")
	}
	for _, field := range []struct {
		name  string
		value string
	}{
		{name: "source", value: manifest.SourcePath},
		{name: "installer", value: manifest.InstallerPath},
		{name: "result", value: manifest.ResultPath},
	} {
		if !manifestPathWithin(style, manifest.TempRoot, field.value) {
			return nil, manifestPathUnix, fmt.Errorf("%s path %q is outside temporary root %q", field.name, field.value, manifest.TempRoot)
		}
	}
	return entries, style, nil
}

func validateManifestOutput(name string, tempRoot string, style manifestPathStyle) error {
	outputStyle, err := validateManifestPath(name)
	if err != nil {
		return fmt.Errorf("manifest path %q: %w", name, err)
	}
	if outputStyle != style || !manifestPathWithin(style, tempRoot, name) {
		return fmt.Errorf("manifest path %q is outside temporary root %q", name, tempRoot)
	}
	if equalManifestPath(style, tempRoot, name) {
		return fmt.Errorf("manifest path must name a file inside temporary root")
	}
	return nil
}

func validateManifestService(goos string, mode Mode, service string) error {
	known := map[string]string{
		"linux":   "fleetpulse.service",
		"darwin":  "com.fleetpulse.agent",
		"windows": "FleetPulse",
	}
	expected, supported := known[goos]
	if !supported {
		return fmt.Errorf("unsupported target operating system %q", goos)
	}
	switch mode {
	case ModeStandalone:
		if service != "" {
			return fmt.Errorf("standalone mode requires an empty service name")
		}
	case ModeService:
		if service != expected {
			return fmt.Errorf("service mode for %s requires service %q", goos, expected)
		}
	default:
		return fmt.Errorf("unsupported mode %q", mode)
	}
	return nil
}

func validateManifestPath(name string) (manifestPathStyle, error) {
	if strings.ContainsRune(name, '\\') || isWindowsDrivePath(name) {
		if err := validateWindowsManifestComponents(name); err != nil {
			return manifestPathWindows, err
		}
		cleaned, err := cleanWindowsPath(name)
		if err != nil {
			return manifestPathWindows, err
		}
		if cleaned != name {
			return manifestPathWindows, fmt.Errorf("path is not canonical")
		}
		return manifestPathWindows, nil
	}
	if !path.IsAbs(name) {
		return manifestPathUnix, fmt.Errorf("path is not absolute")
	}
	if path.Clean(name) != name {
		return manifestPathUnix, fmt.Errorf("path is not canonical")
	}
	return manifestPathUnix, nil
}

func validateWindowsManifestComponents(name string) error {
	normalized := strings.ReplaceAll(name, "/", `\`)
	_, remainder, err := splitWindowsRoot(normalized)
	if err != nil {
		return err
	}
	reserved := map[string]struct{}{
		"CON": {}, "PRN": {}, "AUX": {}, "NUL": {},
		"COM1": {}, "COM2": {}, "COM3": {}, "COM4": {}, "COM5": {}, "COM6": {}, "COM7": {}, "COM8": {}, "COM9": {},
		"LPT1": {}, "LPT2": {}, "LPT3": {}, "LPT4": {}, "LPT5": {}, "LPT6": {}, "LPT7": {}, "LPT8": {}, "LPT9": {},
	}
	for _, component := range strings.Split(remainder, `\`) {
		if component == "" {
			continue
		}
		if strings.ContainsAny(component, `<>:"|?*`) || strings.HasSuffix(component, ".") || strings.HasSuffix(component, " ") {
			return fmt.Errorf("unsupported Windows path component %q", component)
		}
		base := component
		if index := strings.IndexByte(base, '.'); index >= 0 {
			base = base[:index]
		}
		if _, found := reserved[strings.ToUpper(base)]; found {
			return fmt.Errorf("reserved Windows path component %q", component)
		}
	}
	return nil
}

func isWindowsDrivePath(name string) bool {
	return len(name) >= 2 && asciiLetter(name[0]) && name[1] == ':'
}

func equalManifestPath(style manifestPathStyle, left string, right string) bool {
	if style == manifestPathWindows {
		return strings.EqualFold(left, right)
	}
	return left == right
}

func manifestPathWithin(style manifestPathStyle, root string, candidate string) bool {
	if equalManifestPath(style, root, candidate) {
		return true
	}
	separator := "/"
	if style == manifestPathWindows {
		separator = `\`
		root = strings.ToLower(root)
		candidate = strings.ToLower(candidate)
	}
	return strings.HasPrefix(candidate, strings.TrimSuffix(root, separator)+separator)
}

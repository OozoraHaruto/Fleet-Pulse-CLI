package update

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"strings"
)

func detectSystemdService(ctx context.Context, probe Probe) (string, string, bool, error) {
	output, err := probe.Command(ctx, "systemctl", "show", "fleetpulse.service", "--property=LoadState", "--property=ExecStart")
	properties := parseSystemdProperties(output)
	if properties["LoadState"] == "not-found" {
		return "", "", false, nil
	}
	if err != nil {
		return "", "", false, fmt.Errorf("detect systemd service: %w", err)
	}
	if properties["LoadState"] != "loaded" {
		return "", "", false, fmt.Errorf("detect systemd service: unexpected load state %q", properties["LoadState"])
	}
	path, err := parseSystemdExecStart(properties["ExecStart"])
	if err != nil {
		return "", "", false, fmt.Errorf("detect systemd service: %w", err)
	}
	return "fleetpulse.service", path, true, nil
}

func parseSystemdProperties(output []byte) map[string]string {
	properties := make(map[string]string)
	for _, line := range strings.Split(strings.ReplaceAll(string(output), "\r\n", "\n"), "\n") {
		name, value, ok := strings.Cut(line, "=")
		if ok && (name == "LoadState" || name == "ExecStart") {
			properties[name] = value
		}
	}
	return properties
}

func detectLaunchdService(probe Probe) (string, string, bool, error) {
	const plistPath = "/Library/LaunchDaemons/com.fleetpulse.agent.plist"
	contents, err := probe.ReadFile(plistPath)
	if errors.Is(err, fs.ErrNotExist) {
		return "", "", false, nil
	}
	if err != nil {
		return "", "", false, fmt.Errorf("detect launchd service: read %q: %w", plistPath, err)
	}
	path, err := parseLaunchdProgram(contents)
	if err != nil {
		return "", "", false, fmt.Errorf("detect launchd service: %w", err)
	}
	return "com.fleetpulse.agent", path, true, nil
}

func parseSystemdExecStart(input string) (string, error) {
	start := strings.Index(input, "path=")
	if start < 0 {
		return "", fmt.Errorf("missing executable path")
	}
	value := strings.TrimSpace(input[start+len("path="):])
	end := strings.Index(value, ";")
	if end < 0 {
		return "", fmt.Errorf("malformed executable path")
	}
	value = strings.TrimSpace(value[:end])
	value, err := parseQuotedOrBare(value)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(value) {
		return "", fmt.Errorf("executable path %q is not absolute", value)
	}
	return filepath.Clean(value), nil
}

func parseLaunchdProgram(contents []byte) (string, error) {
	decoder := xml.NewDecoder(strings.NewReader(string(contents)))
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			return "", fmt.Errorf("missing ProgramArguments")
		}
		if err != nil {
			return "", fmt.Errorf("decode plist: %w", err)
		}
		start, ok := token.(xml.StartElement)
		if !ok || start.Name.Local != "key" {
			continue
		}
		var key string
		if err := decoder.DecodeElement(&key, &start); err != nil {
			return "", fmt.Errorf("decode plist key: %w", err)
		}
		if key != "ProgramArguments" {
			continue
		}
		path, err := decodeLaunchdArguments(decoder)
		if err != nil {
			return "", err
		}
		if !filepath.IsAbs(path) {
			return "", fmt.Errorf("executable path %q is not absolute", path)
		}
		return filepath.Clean(path), nil
	}
}

func decodeLaunchdArguments(decoder *xml.Decoder) (string, error) {
	for {
		token, err := decoder.Token()
		if err != nil {
			return "", fmt.Errorf("decode ProgramArguments: %w", err)
		}
		start, ok := token.(xml.StartElement)
		if !ok {
			continue
		}
		if start.Name.Local != "array" {
			return "", fmt.Errorf("ProgramArguments is not an array")
		}
		for {
			token, err := decoder.Token()
			if err != nil {
				return "", fmt.Errorf("decode ProgramArguments: %w", err)
			}
			switch element := token.(type) {
			case xml.StartElement:
				if element.Name.Local != "string" {
					return "", fmt.Errorf("ProgramArguments executable is not a string")
				}
				var value string
				if err := decoder.DecodeElement(&value, &element); err != nil {
					return "", fmt.Errorf("decode ProgramArguments executable: %w", err)
				}
				if value == "" {
					return "", fmt.Errorf("missing executable path")
				}
				return value, nil
			case xml.EndElement:
				if element.Name.Local == "array" {
					return "", fmt.Errorf("missing executable path")
				}
			}
		}
	}
}

func parseQuotedOrBare(value string) (string, error) {
	if value == "" {
		return "", fmt.Errorf("missing executable path")
	}
	if value[0] != '"' {
		if strings.ContainsRune(value, '"') {
			return "", fmt.Errorf("malformed executable path quotes")
		}
		return value, nil
	}
	if len(value) < 2 || value[len(value)-1] != '"' || strings.ContainsRune(value[1:len(value)-1], '"') {
		return "", fmt.Errorf("malformed executable path quotes")
	}
	return value[1 : len(value)-1], nil
}

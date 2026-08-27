package update

import (
	"context"
	"fmt"
	"strings"
)

func detectWindowsService(ctx context.Context, probe Probe) (string, string, bool, error) {
	output, err := probe.Command(ctx, "sc.exe", "qc", "FleetPulse")
	if err != nil {
		if windowsServiceNotFound(output) {
			return "", "", false, nil
		}
		return "", "", false, fmt.Errorf("detect Windows service: %w", err)
	}
	binaryPath, err := windowsBinaryPathFromQuery(output)
	if err != nil {
		return "", "", false, fmt.Errorf("detect Windows service: %w", err)
	}
	path, err := parseWindowsBinaryPath(binaryPath)
	if err != nil {
		return "", "", false, fmt.Errorf("detect Windows service: %w", err)
	}
	return "FleetPulse", path, true, nil
}

func parseWindowsBinaryPath(input string) (string, error) {
	input = strings.TrimSpace(input)
	if input == "" {
		return "", fmt.Errorf("missing executable path")
	}
	var path string
	if input[0] == '"' {
		end := strings.IndexRune(input[1:], '"')
		if end < 0 {
			return "", fmt.Errorf("malformed executable path quotes")
		}
		path = input[1 : end+1]
	} else {
		end := strings.IndexAny(input, " \t")
		if end < 0 {
			path = input
		} else {
			path = input[:end]
		}
		if strings.ContainsRune(path, '"') {
			return "", fmt.Errorf("malformed executable path quotes")
		}
	}
	return cleanWindowsPath(path)
}

func windowsBinaryPathFromQuery(output []byte) (string, error) {
	for _, line := range strings.Split(strings.ReplaceAll(string(output), "\r\n", "\n"), "\n") {
		name, value, ok := strings.Cut(line, ":")
		if ok && strings.TrimSpace(name) == "BINARY_PATH_NAME" {
			value = strings.TrimSpace(value)
			if value == "" {
				return "", fmt.Errorf("missing BINARY_PATH_NAME value")
			}
			return value, nil
		}
	}
	return "", fmt.Errorf("missing BINARY_PATH_NAME")
}

func windowsServiceNotFound(output []byte) bool {
	normalized := strings.ToLower(string(output))
	return strings.Contains(normalized, "openservice failed 1060") && strings.Contains(normalized, "service")
}

func cleanWindowsPath(name string) (string, error) {
	name = strings.ReplaceAll(strings.TrimSpace(name), "/", `\`)
	root, remainder, err := splitWindowsRoot(name)
	if err != nil {
		return "", err
	}
	parts := strings.Split(remainder, `\`)
	cleaned := make([]string, 0, len(parts))
	for _, part := range parts {
		switch part {
		case "", ".":
			continue
		case "..":
			if len(cleaned) == 0 {
				return "", fmt.Errorf("path traverses above root")
			}
			cleaned = cleaned[:len(cleaned)-1]
		default:
			cleaned = append(cleaned, part)
		}
	}
	if len(cleaned) == 0 {
		return root, nil
	}
	return root + strings.Join(cleaned, `\`), nil
}

func splitWindowsRoot(name string) (string, string, error) {
	if strings.HasPrefix(name, `\\?\`) || strings.HasPrefix(name, `\\.\`) {
		return "", "", fmt.Errorf("unsupported Windows namespace path")
	}
	if len(name) >= 3 && asciiLetter(name[0]) && name[1] == ':' && name[2] == '\\' {
		return name[:3], name[3:], nil
	}
	if strings.HasPrefix(name, `\\`) {
		parts := strings.Split(name[2:], `\`)
		if len(parts) < 3 || parts[0] == "" || parts[1] == "" {
			return "", "", fmt.Errorf("invalid UNC path")
		}
		return `\\` + parts[0] + `\` + parts[1] + `\`, strings.Join(parts[2:], `\`), nil
	}
	return "", "", fmt.Errorf("path is not absolute")
}

func windowsResolverPath(name string) (string, error) {
	normalized := strings.ReplaceAll(strings.TrimSpace(name), "/", `\`)
	const prefix = `\\?\`
	if !strings.HasPrefix(normalized, prefix) {
		return normalized, nil
	}
	remainder := normalized[len(prefix):]
	if len(remainder) >= 3 && asciiLetter(remainder[0]) && remainder[1] == ':' && remainder[2] == '\\' {
		return remainder, nil
	}
	const uncPrefix = `UNC\`
	if strings.HasPrefix(strings.ToUpper(remainder), uncPrefix) {
		unc := `\\` + remainder[len(uncPrefix):]
		if _, _, err := splitWindowsRoot(unc); err != nil {
			return "", err
		}
		return unc, nil
	}
	return "", fmt.Errorf("unsupported resolved Windows namespace path")
}

func windowsParent(name string) string {
	index := strings.LastIndex(name, `\`)
	if index < 0 {
		return name
	}
	if index == 2 && len(name) >= 3 && name[1] == ':' {
		return name[:3]
	}
	return name[:index]
}

func asciiLetter(character byte) bool {
	return character >= 'a' && character <= 'z' || character >= 'A' && character <= 'Z'
}

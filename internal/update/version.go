package update

import (
	"fmt"
	"strconv"
	"strings"
)

type parsedVersion struct {
	major      uint64
	minor      uint64
	patch      uint64
	prerelease []string
}

func ValidateReleaseTag(tag string) error {
	_, err := parseReleaseTag(tag)
	if err != nil {
		return fmt.Errorf("validate release tag %q: %w", tag, err)
	}
	return nil
}

func CompareReleaseTags(current string, target string) (comparison int, comparable bool, err error) {
	targetVersion, err := parseReleaseTag(target)
	if err != nil {
		return 0, false, fmt.Errorf("compare release tags: target: %w", err)
	}
	currentVersion, err := parseReleaseTag(current)
	if err != nil {
		return 0, false, nil
	}
	return compareVersions(currentVersion, targetVersion), true, nil
}

func parseReleaseTag(tag string) (parsedVersion, error) {
	if len(tag) < 2 || tag[0] != 'v' {
		return parsedVersion{}, fmt.Errorf("missing v prefix")
	}
	if strings.Contains(tag, "+") {
		return parsedVersion{}, fmt.Errorf("build metadata is unsupported")
	}

	versionText := tag[1:]
	core := versionText
	var prerelease []string
	if separator := strings.IndexByte(versionText, '-'); separator >= 0 {
		core = versionText[:separator]
		prereleaseText := versionText[separator+1:]
		if prereleaseText == "" {
			return parsedVersion{}, fmt.Errorf("empty prerelease")
		}
		prerelease = strings.Split(prereleaseText, ".")
		for _, identifier := range prerelease {
			if err := validatePrereleaseIdentifier(identifier); err != nil {
				return parsedVersion{}, err
			}
		}
	}

	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return parsedVersion{}, fmt.Errorf("release version must have major, minor, and patch")
	}
	major, err := parseCoreNumber(parts[0])
	if err != nil {
		return parsedVersion{}, fmt.Errorf("major: %w", err)
	}
	minor, err := parseCoreNumber(parts[1])
	if err != nil {
		return parsedVersion{}, fmt.Errorf("minor: %w", err)
	}
	patch, err := parseCoreNumber(parts[2])
	if err != nil {
		return parsedVersion{}, fmt.Errorf("patch: %w", err)
	}
	return parsedVersion{major: major, minor: minor, patch: patch, prerelease: prerelease}, nil
}

func parseCoreNumber(value string) (uint64, error) {
	if value == "" {
		return 0, fmt.Errorf("empty numeric component")
	}
	if len(value) > 1 && value[0] == '0' {
		return 0, fmt.Errorf("leading zero")
	}
	for _, character := range []byte(value) {
		if character < '0' || character > '9' {
			return 0, fmt.Errorf("non-numeric component")
		}
	}
	number, err := strconv.ParseUint(value, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("numeric component: %w", err)
	}
	return number, nil
}

func validatePrereleaseIdentifier(identifier string) error {
	if identifier == "" {
		return fmt.Errorf("empty prerelease identifier")
	}
	numeric := true
	for _, character := range []byte(identifier) {
		if (character < '0' || character > '9') && (character < 'A' || character > 'Z') && (character < 'a' || character > 'z') && character != '-' {
			return fmt.Errorf("invalid prerelease identifier")
		}
		if character < '0' || character > '9' {
			numeric = false
		}
	}
	if numeric && len(identifier) > 1 && identifier[0] == '0' {
		return fmt.Errorf("numeric prerelease identifier has leading zero")
	}
	return nil
}

func compareVersions(left parsedVersion, right parsedVersion) int {
	if comparison := compareUint64(left.major, right.major); comparison != 0 {
		return comparison
	}
	if comparison := compareUint64(left.minor, right.minor); comparison != 0 {
		return comparison
	}
	if comparison := compareUint64(left.patch, right.patch); comparison != 0 {
		return comparison
	}
	if len(left.prerelease) == 0 && len(right.prerelease) == 0 {
		return 0
	}
	if len(left.prerelease) == 0 {
		return 1
	}
	if len(right.prerelease) == 0 {
		return -1
	}
	for index := 0; index < min(len(left.prerelease), len(right.prerelease)); index++ {
		if comparison := comparePrereleaseIdentifiers(left.prerelease[index], right.prerelease[index]); comparison != 0 {
			return comparison
		}
	}
	return compareInt(len(left.prerelease), len(right.prerelease))
}

func comparePrereleaseIdentifiers(left string, right string) int {
	leftNumeric := isNumeric(left)
	rightNumeric := isNumeric(right)
	if leftNumeric && rightNumeric {
		if comparison := compareInt(len(left), len(right)); comparison != 0 {
			return comparison
		}
		return strings.Compare(left, right)
	}
	if leftNumeric {
		return -1
	}
	if rightNumeric {
		return 1
	}
	return strings.Compare(left, right)
}

func isNumeric(value string) bool {
	for _, character := range []byte(value) {
		if character < '0' || character > '9' {
			return false
		}
	}
	return true
}

func compareUint64(left uint64, right uint64) int {
	if left < right {
		return -1
	}
	if left > right {
		return 1
	}
	return 0
}

func compareInt(left int, right int) int {
	if left < right {
		return -1
	}
	if left > right {
		return 1
	}
	return 0
}

package update

import (
	"fmt"
	"net/url"
	"strings"
)

type Artifact struct {
	ArchiveName   string
	ChecksumName  string
	PackageDir    string
	BinaryName    string
	HelperName    string
	InstallerName string
	TargetOS      string
}

func SelectArtifact(version string, goos string, goarch string) (Artifact, error) {
	if err := ValidateReleaseTag(version); err != nil {
		return Artifact{}, fmt.Errorf("select artifact for %s/%s: %w", goos, goarch, err)
	}

	artifactOS := goos
	extension := "tar.gz"
	binaryName := "fleetpulse"
	helperName := "update-helper.sh"
	installerName := "install.sh"

	switch {
	case goos == "linux" && (goarch == "amd64" || goarch == "arm64"):
	case goos == "darwin" && (goarch == "amd64" || goarch == "arm64"):
		artifactOS = "macos"
	case goos == "windows" && goarch == "amd64":
		extension = "zip"
		binaryName = "fleetpulse.exe"
		helperName = "update-helper.ps1"
		installerName = "install.ps1"
	default:
		return Artifact{}, fmt.Errorf("select artifact for %s/%s: unsupported target", goos, goarch)
	}

	packageDir := fmt.Sprintf("fleetpulse-%s-%s-%s", version, artifactOS, goarch)
	archiveName := packageDir + "." + extension
	return Artifact{
		ArchiveName:   archiveName,
		ChecksumName:  archiveName + ".sha256",
		PackageDir:    packageDir,
		BinaryName:    binaryName,
		HelperName:    helperName,
		InstallerName: installerName,
		TargetOS:      goos,
	}, nil
}

func ReleaseAPIURL(repository string, requestedVersion string) string {
	if !validRepository(repository) {
		return ""
	}
	base := "https://api.github.com/repos/" + repository + "/releases"
	if requestedVersion == "" {
		return base + "/latest"
	}
	if ValidateReleaseTag(requestedVersion) != nil {
		return ""
	}
	return base + "/tags/" + url.PathEscape(requestedVersion)
}

func AssetURL(repository string, version string, name string) string {
	if !validRepository(repository) || ValidateReleaseTag(version) != nil || !validAssetName(name) {
		return ""
	}
	return "https://github.com/" + repository + "/releases/download/" + url.PathEscape(version) + "/" + url.PathEscape(name)
}

func validRepository(repository string) bool {
	parts := strings.Split(repository, "/")
	return len(parts) == 2 && validRepositoryPart(parts[0]) && validRepositoryPart(parts[1])
}

func validRepositoryPart(part string) bool {
	if part == "" || part == "." || part == ".." {
		return false
	}
	for _, character := range []byte(part) {
		if (character < '0' || character > '9') && (character < 'A' || character > 'Z') && (character < 'a' || character > 'z') && character != '-' && character != '_' && character != '.' {
			return false
		}
	}
	return true
}

func validAssetName(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	for _, character := range []byte(name) {
		if (character < '0' || character > '9') && (character < 'A' || character > 'Z') && (character < 'a' || character > 'z') && character != '-' && character != '_' && character != '.' {
			return false
		}
	}
	return true
}

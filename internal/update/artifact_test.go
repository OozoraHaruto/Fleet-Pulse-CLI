package update

import (
	"net/url"
	"testing"
)

func TestSelectArtifact(t *testing.T) {
	tests := map[string]struct {
		version string
		goos    string
		goarch  string
		want    Artifact
		wantErr bool
	}{
		"linux amd64": {
			version: "v1.2.3", goos: "linux", goarch: "amd64",
			want: Artifact{
				ArchiveName: "fleetpulse-v1.2.3-linux-amd64.tar.gz", ChecksumName: "fleetpulse-v1.2.3-linux-amd64.tar.gz.sha256",
				PackageDir: "fleetpulse-v1.2.3-linux-amd64", BinaryName: "fleetpulse", HelperName: "update-helper.sh", InstallerName: "install.sh", TargetOS: "linux",
			},
		},
		"linux arm64": {
			version: "v1.2.3", goos: "linux", goarch: "arm64",
			want: Artifact{
				ArchiveName: "fleetpulse-v1.2.3-linux-arm64.tar.gz", ChecksumName: "fleetpulse-v1.2.3-linux-arm64.tar.gz.sha256",
				PackageDir: "fleetpulse-v1.2.3-linux-arm64", BinaryName: "fleetpulse", HelperName: "update-helper.sh", InstallerName: "install.sh", TargetOS: "linux",
			},
		},
		"darwin amd64": {
			version: "v1.2.3", goos: "darwin", goarch: "amd64",
			want: Artifact{
				ArchiveName: "fleetpulse-v1.2.3-macos-amd64.tar.gz", ChecksumName: "fleetpulse-v1.2.3-macos-amd64.tar.gz.sha256",
				PackageDir: "fleetpulse-v1.2.3-macos-amd64", BinaryName: "fleetpulse", HelperName: "update-helper.sh", InstallerName: "install.sh", TargetOS: "darwin",
			},
		},
		"darwin arm64": {
			version: "v1.2.3", goos: "darwin", goarch: "arm64",
			want: Artifact{
				ArchiveName: "fleetpulse-v1.2.3-macos-arm64.tar.gz", ChecksumName: "fleetpulse-v1.2.3-macos-arm64.tar.gz.sha256",
				PackageDir: "fleetpulse-v1.2.3-macos-arm64", BinaryName: "fleetpulse", HelperName: "update-helper.sh", InstallerName: "install.sh", TargetOS: "darwin",
			},
		},
		"windows amd64": {
			version: "v1.2.3", goos: "windows", goarch: "amd64",
			want: Artifact{
				ArchiveName: "fleetpulse-v1.2.3-windows-amd64.zip", ChecksumName: "fleetpulse-v1.2.3-windows-amd64.zip.sha256",
				PackageDir: "fleetpulse-v1.2.3-windows-amd64", BinaryName: "fleetpulse.exe", HelperName: "update-helper.ps1", InstallerName: "install.ps1", TargetOS: "windows",
			},
		},
		"windows arm64":     {version: "v1.2.3", goos: "windows", goarch: "arm64", wantErr: true},
		"freebsd":           {version: "v1.2.3", goos: "freebsd", goarch: "amd64", wantErr: true},
		"malformed version": {version: "1.2.3", goos: "linux", goarch: "amd64", wantErr: true},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := SelectArtifact(tc.version, tc.goos, tc.goarch)
			if (err != nil) != tc.wantErr {
				t.Fatalf("SelectArtifact(%q, %q, %q) error = %v, wantErr %v", tc.version, tc.goos, tc.goarch, err, tc.wantErr)
			}
			if got != tc.want {
				t.Errorf("SelectArtifact(%q, %q, %q) = %#v, want %#v", tc.version, tc.goos, tc.goarch, got, tc.want)
			}
		})
	}
}

func TestReleaseAPIURL(t *testing.T) {
	tests := map[string]struct {
		repository       string
		requestedVersion string
		want             string
	}{
		"latest":                    {repository: "OozoraHaruto/Fleet-Pulse-CLI", want: "https://api.github.com/repos/OozoraHaruto/Fleet-Pulse-CLI/releases/latest"},
		"exact encoded tag":         {repository: "OozoraHaruto/Fleet-Pulse-CLI", requestedVersion: "v1.2.3-alpha-beta", want: "https://api.github.com/repos/OozoraHaruto/Fleet-Pulse-CLI/releases/tags/" + url.PathEscape("v1.2.3-alpha-beta")},
		"invalid missing name":      {repository: "OozoraHaruto"},
		"invalid extra segment":     {repository: "OozoraHaruto/Fleet-Pulse-CLI/releases"},
		"invalid encoded separator": {repository: "OozoraHaruto%2FFleet-Pulse-CLI"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			got := ReleaseAPIURL(tc.repository, tc.requestedVersion)
			if got != tc.want {
				t.Fatalf("ReleaseAPIURL(%q, %q) = %q, want %q", tc.repository, tc.requestedVersion, got, tc.want)
			}
		})
	}
}

func TestAssetURL(t *testing.T) {
	tests := map[string]struct {
		repository string
		version    string
		name       string
		want       string
	}{
		"asset":              {repository: "OozoraHaruto/Fleet-Pulse-CLI", version: "v1.2.3-ci.7", name: "fleetpulse-v1.2.3-linux-amd64.tar.gz", want: "https://github.com/OozoraHaruto/Fleet-Pulse-CLI/releases/download/v1.2.3-ci.7/fleetpulse-v1.2.3-linux-amd64.tar.gz"},
		"invalid repository": {repository: "https://github.com/OozoraHaruto/Fleet-Pulse-CLI", version: "v1.2.3", name: "asset.tar.gz"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			got := AssetURL(tc.repository, tc.version, tc.name)
			if got != tc.want {
				t.Fatalf("AssetURL(%q, %q, %q) = %q, want %q", tc.repository, tc.version, tc.name, got, tc.want)
			}
		})
	}
}

package update

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
)

type Request struct {
	CurrentVersion   string
	CurrentCommit    string
	GOOS             string
	GOARCH           string
	RequestedVersion string
	ExecutablePath   string
}

type Inspection struct {
	Request        Request
	Release        Release
	Artifact       Artifact
	Installation   Installation
	AlreadyCurrent bool
	Comparable     bool
}

type Prepared struct {
	Inspection   Inspection
	Staged       StagedPackage
	ManifestPath string
}

type Manager struct {
	Client   Client
	Probe    Probe
	Launcher *Launcher
	TempBase string
	PID      func() int
	AssetURL func(repository string, version string, name string) string
}

func (m Manager) Inspect(ctx context.Context, request Request) (Inspection, error) {
	var inspection Inspection
	if err := validateRequest(request); err != nil {
		return inspection, err
	}
	release, err := m.Client.Resolve(ctx, request.RequestedVersion)
	if err != nil {
		return inspection, err
	}
	artifact, err := SelectArtifact(release.Tag, request.GOOS, request.GOARCH)
	if err != nil {
		return inspection, err
	}
	comparison, comparable, err := CompareReleaseTags(request.CurrentVersion, release.Tag)
	if err != nil {
		return inspection, fmt.Errorf("inspect release %q: %w", release.Tag, err)
	}
	installation, err := DetectInstallation(ctx, request.GOOS, request.ExecutablePath, m.Probe)
	if err != nil {
		return inspection, err
	}
	if installation.Mode == ModeDocker {
		return inspection, fmt.Errorf("inspect release %q: Docker deployments must be updated by pulling and redeploying the FleetPulse image", release.Tag)
	}
	return Inspection{
		Request:        request,
		Release:        release,
		Artifact:       artifact,
		Installation:   installation,
		AlreadyCurrent: comparable && comparison == 0,
		Comparable:     comparable,
	}, nil
}

func (m Manager) Stage(ctx context.Context, inspection Inspection) (prepared Prepared, err error) {
	if inspection.AlreadyCurrent {
		return Prepared{}, fmt.Errorf("stage release %q: already current", inspection.Release.Tag)
	}
	if inspection.Release.Tag == "" || inspection.Artifact.ArchiveName == "" || inspection.Installation.TargetPath == "" {
		return Prepared{}, fmt.Errorf("stage release %q: incomplete inspection", inspection.Release.Tag)
	}
	root, err := os.MkdirTemp(m.tempBase(), ".fleetpulse-update-*")
	if err != nil {
		return Prepared{}, fmt.Errorf("stage release %q: create temporary root: %w", inspection.Release.Tag, err)
	}
	defer func() {
		if err != nil {
			if removeErr := os.RemoveAll(root); removeErr != nil {
				err = fmt.Errorf("%w; remove temporary root %q: %v", err, root, removeErr)
			}
			prepared = Prepared{}
		}
	}()

	archiveURL := m.assetURL(m.Client.Repository, inspection.Release.Tag, inspection.Artifact.ArchiveName)
	checksumURL := m.assetURL(m.Client.Repository, inspection.Release.Tag, inspection.Artifact.ChecksumName)
	if archiveURL == "" || checksumURL == "" {
		return Prepared{}, fmt.Errorf("stage release %q: invalid asset or checksum URL", inspection.Release.Tag)
	}

	archivePath := filepath.Join(root, inspection.Artifact.ArchiveName)
	checksumPath := filepath.Join(root, inspection.Artifact.ChecksumName)
	if err = m.Client.Download(ctx, archiveURL, archivePath); err != nil {
		return Prepared{}, err
	}
	if err = m.Client.Download(ctx, checksumURL, checksumPath); err != nil {
		return Prepared{}, err
	}
	if err = VerifyChecksum(archivePath, checksumPath, inspection.Artifact.ArchiveName); err != nil {
		return Prepared{}, err
	}

	packagePath := filepath.Join(root, "package")
	staged, err := ExtractPackage(archivePath, packagePath, inspection.Artifact)
	if err != nil {
		return Prepared{}, err
	}

	manifestPath := filepath.Join(root, "apply.manifest")
	manifest := ApplyManifest{
		TargetOS:      inspection.Request.GOOS,
		ParentPID:     m.pid(),
		Version:       inspection.Release.Tag,
		SourcePath:    staged.BinaryPath,
		TargetPath:    inspection.Installation.TargetPath,
		BackupPath:    inspection.Installation.TargetPath + ".old",
		Mode:          inspection.Installation.Mode,
		ServiceName:   inspection.Installation.ServiceName,
		InstallerPath: staged.InstallerPath,
		ResultPath:    filepath.Join(root, "update-result.txt"),
		TempRoot:      root,
	}
	if err = WriteManifest(manifestPath, manifest); err != nil {
		return Prepared{}, err
	}

	return Prepared{Inspection: inspection, Staged: staged, ManifestPath: manifestPath}, nil
}

func (m Manager) Launch(prepared Prepared) error {
	if prepared.ManifestPath == "" || prepared.Staged.HelperPath == "" {
		return fmt.Errorf("launch update helper: incomplete preparation")
	}
	if m.Launcher == nil {
		return fmt.Errorf("launch update helper: missing launcher")
	}
	if m.Launcher.Reporter == nil {
		m.Launcher.Reporter = func(error) {}
	}
	if err := m.Launcher.Start(prepared.ManifestPath, prepared.Staged.HelperPath, prepared.Inspection.Installation.NeedsElevation); err != nil {
		return fmt.Errorf("launch update helper: %w", err)
	}
	return nil
}

func (m Manager) pid() int {
	if m.PID != nil {
		return m.PID()
	}
	return os.Getpid()
}

func (m Manager) tempBase() string {
	if m.TempBase != "" {
		return m.TempBase
	}
	return os.TempDir()
}

func (m Manager) assetURL(repository string, version string, name string) string {
	if m.AssetURL != nil {
		return m.AssetURL(repository, version, name)
	}
	return AssetURL(repository, version, name)
}

func validateRequest(request Request) error {
	if request.GOOS == "" || request.GOARCH == "" {
		return fmt.Errorf("inspect release: missing platform")
	}
	if request.ExecutablePath == "" {
		return fmt.Errorf("inspect release: missing executable path")
	}
	if request.RequestedVersion != "" {
		if err := ValidateReleaseTag(request.RequestedVersion); err != nil {
			return fmt.Errorf("inspect release: %w", err)
		}
	}
	return nil
}

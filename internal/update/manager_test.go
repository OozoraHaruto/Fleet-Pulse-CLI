package update

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
)

func testProbe() Probe {
	return Probe{
		Exists:   func(string) bool { return false },
		ReadFile: func(string) ([]byte, error) { return nil, os.ErrNotExist },
		Command: func(_ context.Context, name string, _ ...string) ([]byte, error) {
			if name == "systemctl" {
				return []byte("LoadState=not-found\n"), nil
			}
			return nil, fmt.Errorf("no command")
		},
		Writable:   func(string) bool { return true },
		CanReplace: func(string) bool { return true },
		Resolve:    func(name string) (string, error) { return name, nil },
	}
}

func dockerProbe() Probe {
	probe := testProbe()
	probe.Exists = func(name string) bool { return name == "/.dockerenv" }
	return probe
}

func buildArtifact(t *testing.T, version string) Artifact {
	t.Helper()
	artifact, err := SelectArtifact(version, runtime.GOOS, runtime.GOARCH)
	if err != nil {
		t.Fatalf("SelectArtifact(%q, %s, %s) error = %v", version, runtime.GOOS, runtime.GOARCH, err)
	}
	return artifact
}

func buildTarGz(t *testing.T, artifact Artifact) []byte {
	t.Helper()
	var buffer bytes.Buffer
	gzipWriter := gzip.NewWriter(&buffer)
	tarWriter := tar.NewWriter(gzipWriter)
	header := &tar.Header{Name: artifact.PackageDir + "/", Mode: 0o755, Typeflag: tar.TypeDir}
	if err := tarWriter.WriteHeader(header); err != nil {
		t.Fatalf("write tar directory header: %v", err)
	}
	files := []struct {
		name string
		body string
	}{
		{name: artifact.BinaryName, body: "binary"},
		{name: artifact.HelperName, body: "helper"},
		{name: artifact.InstallerName, body: "installer"},
	}
	for _, file := range files {
		entry := &tar.Header{Name: artifact.PackageDir + "/" + file.name, Mode: 0o755, Size: int64(len(file.body)), Typeflag: tar.TypeReg}
		if err := tarWriter.WriteHeader(entry); err != nil {
			t.Fatalf("write tar entry header: %v", err)
		}
		if _, err := io.WriteString(tarWriter, file.body); err != nil {
			t.Fatalf("write tar entry body: %v", err)
		}
	}
	if err := tarWriter.Close(); err != nil {
		t.Fatalf("close tar writer: %v", err)
	}
	if err := gzipWriter.Close(); err != nil {
		t.Fatalf("close gzip writer: %v", err)
	}
	return buffer.Bytes()
}

func checksumLine(archiveBytes []byte, archiveName string) string {
	sum := sha256.Sum256(archiveBytes)
	return hex.EncodeToString(sum[:]) + "  " + archiveName + "\n"
}

func releaseMetadata(tag string) string {
	payload, err := json.Marshal(struct {
		Tag string `json:"tag_name"`
	}{Tag: tag})
	if err != nil {
		panic(err)
	}
	return string(payload)
}

type fixtureServer struct {
	server        *httptest.Server
	assetRequests atomic.Int64
}

func newFixtureServer(t *testing.T, tag string, artifact Artifact, archiveBytes []byte) *fixtureServer {
	t.Helper()
	checksum := checksumLine(archiveBytes, artifact.ArchiveName)
	mux := http.NewServeMux()
	mux.HandleFunc("/releases/latest", func(writer http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(writer, releaseMetadata(tag))
	})
	mux.HandleFunc("/releases/tags/", func(writer http.ResponseWriter, request *http.Request) {
		_, _ = io.WriteString(writer, releaseMetadata(tag))
	})
	fixture := &fixtureServer{}
	mux.HandleFunc("/assets/", func(writer http.ResponseWriter, request *http.Request) {
		fixture.assetRequests.Add(1)
		switch request.URL.Path {
		case "/assets/" + artifact.ArchiveName:
			_, _ = writer.Write(archiveBytes)
		case "/assets/" + artifact.ChecksumName:
			_, _ = io.WriteString(writer, checksum)
		default:
			http.NotFound(writer, request)
		}
	})
	fixture.server = httptest.NewServer(mux)
	t.Cleanup(fixture.server.Close)
	return fixture
}

func (fixture *fixtureServer) apiURL(_ string, version string) string {
	if version == "" {
		return fixture.server.URL + "/releases/latest"
	}
	return fixture.server.URL + "/releases/tags/" + version
}

func (fixture *fixtureServer) assetURL(_ string, _ string, name string) string {
	return fixture.server.URL + "/assets/" + name
}

func newTestManager(t *testing.T, fixture *fixtureServer, probe Probe, tag string) Manager {
	t.Helper()
	client := NewClient(fixture.server.Client(), "test/repo", "")
	client.APIURL = fixture.apiURL
	return Manager{
		Client:   client,
		Probe:    probe,
		TempBase: t.TempDir(),
		PID:      func() int { return 424242 },
		AssetURL: fixture.assetURL,
	}
}

func testRequest(t *testing.T, fixture *fixtureServer, requested string) Request {
	t.Helper()
	return Request{
		CurrentVersion:   "v1.0.0",
		CurrentCommit:    "commit-old",
		GOOS:             runtime.GOOS,
		GOARCH:           runtime.GOARCH,
		RequestedVersion: requested,
		ExecutablePath:   filepath.Join(t.TempDir(), "fleetpulse"),
	}
}

func TestManagerInspectLatestStableDoesNotDownloadAssets(t *testing.T) {
	artifact := buildArtifact(t, "v1.1.0")
	fixture := newFixtureServer(t, "v1.1.0", artifact, buildTarGz(t, artifact))
	manager := newTestManager(t, fixture, testProbe(), "v1.1.0")

	inspection, err := manager.Inspect(context.Background(), testRequest(t, fixture, ""))
	if err != nil {
		t.Fatalf("Inspect() error = %v", err)
	}
	if inspection.Release.Tag != "v1.1.0" {
		t.Fatalf("Inspect() release tag = %q, want v1.1.0", inspection.Release.Tag)
	}
	if inspection.AlreadyCurrent {
		t.Fatal("Inspect() AlreadyCurrent = true, want false")
	}
	if !inspection.Comparable {
		t.Fatal("Inspect() Comparable = false, want true")
	}
	if inspection.Installation.Mode != ModeStandalone {
		t.Fatalf("Inspect() mode = %q, want standalone", inspection.Installation.Mode)
	}
	if fixture.assetRequests.Load() != 0 {
		t.Fatalf("Inspect() requested %d asset URLs, want 0", fixture.assetRequests.Load())
	}
}

func TestManagerInspectExactPrerelease(t *testing.T) {
	artifact := buildArtifact(t, "v1.2.0-rc.1")
	fixture := newFixtureServer(t, "v1.2.0-rc.1", artifact, buildTarGz(t, artifact))
	manager := newTestManager(t, fixture, testProbe(), "v1.2.0-rc.1")

	inspection, err := manager.Inspect(context.Background(), testRequest(t, fixture, "v1.2.0-rc.1"))
	if err != nil {
		t.Fatalf("Inspect() error = %v", err)
	}
	if inspection.Release.Tag != "v1.2.0-rc.1" {
		t.Fatalf("Inspect() release tag = %q, want v1.2.0-rc.1", inspection.Release.Tag)
	}
	if inspection.Artifact.ArchiveName == "" {
		t.Fatal("Inspect() did not select an artifact")
	}
}

func TestManagerInspectAlreadyCurrent(t *testing.T) {
	artifact := buildArtifact(t, "v1.0.0")
	fixture := newFixtureServer(t, "v1.0.0", artifact, buildTarGz(t, artifact))
	manager := newTestManager(t, fixture, testProbe(), "v1.0.0")

	inspection, err := manager.Inspect(context.Background(), testRequest(t, fixture, "v1.0.0"))
	if err != nil {
		t.Fatalf("Inspect() error = %v", err)
	}
	if !inspection.AlreadyCurrent {
		t.Fatal("Inspect() AlreadyCurrent = false, want true")
	}
}

func TestManagerInspectExplicitOlderIsRollbackTarget(t *testing.T) {
	artifact := buildArtifact(t, "v0.9.0")
	fixture := newFixtureServer(t, "v0.9.0", artifact, buildTarGz(t, artifact))
	manager := newTestManager(t, fixture, testProbe(), "v0.9.0")

	inspection, err := manager.Inspect(context.Background(), testRequest(t, fixture, "v0.9.0"))
	if err != nil {
		t.Fatalf("Inspect() error = %v", err)
	}
	if inspection.AlreadyCurrent {
		t.Fatal("Inspect() AlreadyCurrent = true, want false for explicit older rollback")
	}
	if !inspection.Comparable {
		t.Fatal("Inspect() Comparable = false, want true")
	}
}

func TestManagerInspectUnsupportedPlatform(t *testing.T) {
	artifact := buildArtifact(t, "v1.1.0")
	fixture := newFixtureServer(t, "v1.1.0", artifact, buildTarGz(t, artifact))
	manager := newTestManager(t, fixture, testProbe(), "v1.1.0")

	request := testRequest(t, fixture, "")
	request.GOARCH = "mips"
	_, err := manager.Inspect(context.Background(), request)
	if err == nil || !strings.Contains(err.Error(), "unsupported target") {
		t.Fatalf("Inspect() error = %v, want unsupported target", err)
	}
	if fixture.assetRequests.Load() != 0 {
		t.Fatalf("Inspect() requested %d asset URLs before platform validation", fixture.assetRequests.Load())
	}
}

func TestManagerInspectRejectsMalformedRequestedVersion(t *testing.T) {
	artifact := buildArtifact(t, "v1.1.0")
	fixture := newFixtureServer(t, "v1.1.0", artifact, buildTarGz(t, artifact))
	manager := newTestManager(t, fixture, testProbe(), "v1.1.0")

	_, err := manager.Inspect(context.Background(), testRequest(t, fixture, "1.1.0"))
	if err == nil || !strings.Contains(err.Error(), "missing v prefix") {
		t.Fatalf("Inspect() error = %v, want malformed version rejection", err)
	}
}

func TestManagerInspectDockerRejection(t *testing.T) {
	artifact := buildArtifact(t, "v1.1.0")
	fixture := newFixtureServer(t, "v1.1.0", artifact, buildTarGz(t, artifact))
	manager := newTestManager(t, fixture, dockerProbe(), "v1.1.0")

	_, err := manager.Inspect(context.Background(), testRequest(t, fixture, ""))
	if err == nil || !strings.Contains(err.Error(), "Docker deployments must be updated by pulling and redeploying") {
		t.Fatalf("Inspect() error = %v, want Docker guidance", err)
	}
	if fixture.assetRequests.Load() != 0 {
		t.Fatalf("Inspect() requested %d asset URLs before Docker rejection", fixture.assetRequests.Load())
	}
}

func TestManagerStageDownloadsVerifiesExtractsAndWritesManifest(t *testing.T) {
	artifact := buildArtifact(t, "v1.1.0")
	fixture := newFixtureServer(t, "v1.1.0", artifact, buildTarGz(t, artifact))
	manager := newTestManager(t, fixture, testProbe(), "v1.1.0")

	request := testRequest(t, fixture, "")
	inspection, err := manager.Inspect(context.Background(), request)
	if err != nil {
		t.Fatalf("Inspect() error = %v", err)
	}
	prepared, err := manager.Stage(context.Background(), inspection)
	if err != nil {
		t.Fatalf("Stage() error = %v", err)
	}
	if prepared.ManifestPath == "" {
		t.Fatal("Stage() ManifestPath is empty")
	}
	if prepared.Staged.BinaryPath == "" || prepared.Staged.HelperPath == "" || prepared.Staged.InstallerPath == "" {
		t.Fatal("Stage() staged package is incomplete")
	}
	for _, required := range []string{prepared.ManifestPath, prepared.Staged.BinaryPath, prepared.Staged.HelperPath, prepared.Staged.InstallerPath} {
		if _, statErr := os.Stat(required); statErr != nil {
			t.Fatalf("Stage() did not produce %q: %v", required, statErr)
		}
	}
	if fixture.assetRequests.Load() != 2 {
		t.Fatalf("Stage() requested %d asset URLs, want 2", fixture.assetRequests.Load())
	}

	manifestBytes, err := os.ReadFile(prepared.ManifestPath)
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	manifestText := string(manifestBytes)
	for _, token := range []string{inspection.Release.Tag, inspection.Installation.TargetPath, "424242", "update-result.txt", "temp_root"} {
		if !strings.Contains(manifestText, token) {
			t.Fatalf("manifest does not contain %q:\n%s", token, manifestText)
		}
	}
	if strings.Contains(manifestText, "test/repo") || strings.Contains(manifestText, "Authorization") {
		t.Fatalf("manifest leaks repository or authorization data:\n%s", manifestText)
	}
}

func TestManagerStageChecksumMismatchRemovesTempRoot(t *testing.T) {
	artifact := buildArtifact(t, "v1.1.0")
	archiveBytes := buildTarGz(t, artifact)
	// Serve the real archive but a checksum for different content so verification fails.
	otherSum := sha256.Sum256([]byte("different content"))
	wrongChecksum := hex.EncodeToString(otherSum[:]) + "  " + artifact.ArchiveName + "\n"
	mux := http.NewServeMux()
	mux.HandleFunc("/releases/latest", func(writer http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(writer, releaseMetadata("v1.1.0"))
	})
	fixture := &fixtureServer{}
	mux.HandleFunc("/assets/", func(writer http.ResponseWriter, request *http.Request) {
		fixture.assetRequests.Add(1)
		switch request.URL.Path {
		case "/assets/" + artifact.ArchiveName:
			_, _ = writer.Write(archiveBytes)
		case "/assets/" + artifact.ChecksumName:
			_, _ = io.WriteString(writer, wrongChecksum)
		default:
			http.NotFound(writer, request)
		}
	})
	fixture.server = httptest.NewServer(mux)
	t.Cleanup(fixture.server.Close)

	client := NewClient(fixture.server.Client(), "test/repo", "")
	client.APIURL = fixture.apiURL
	manager := Manager{
		Client:   client,
		Probe:    testProbe(),
		TempBase: t.TempDir(),
		PID:      func() int { return 424242 },
		AssetURL: fixture.assetURL,
	}

	request := testRequest(t, fixture, "")
	inspection, err := manager.Inspect(context.Background(), request)
	if err != nil {
		t.Fatalf("Inspect() error = %v", err)
	}
	tempBase := manager.TempBase
	_, err = manager.Stage(context.Background(), inspection)
	if err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("Stage() error = %v, want checksum mismatch", err)
	}
	entries, readErr := os.ReadDir(tempBase)
	if readErr != nil {
		t.Fatalf("read temp base: %v", readErr)
	}
	if len(entries) != 0 {
		t.Fatalf("Stage() left %d entries in temp root after checksum failure", len(entries))
	}
}

func TestManagerStageExtractFailureRemovesTempRoot(t *testing.T) {
	artifact := buildArtifact(t, "v1.1.0")
	// Serve garbage archive bytes whose checksum matches, so verification passes then extraction fails.
	garbage := []byte("this is not a gzip archive")
	sum := sha256.Sum256(garbage)
	checksum := hex.EncodeToString(sum[:]) + "  " + artifact.ArchiveName + "\n"
	mux := http.NewServeMux()
	mux.HandleFunc("/releases/latest", func(writer http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(writer, releaseMetadata("v1.1.0"))
	})
	fixture := &fixtureServer{}
	mux.HandleFunc("/assets/", func(writer http.ResponseWriter, request *http.Request) {
		fixture.assetRequests.Add(1)
		switch request.URL.Path {
		case "/assets/" + artifact.ArchiveName:
			_, _ = writer.Write(garbage)
		case "/assets/" + artifact.ChecksumName:
			_, _ = io.WriteString(writer, checksum)
		default:
			http.NotFound(writer, request)
		}
	})
	fixture.server = httptest.NewServer(mux)
	t.Cleanup(fixture.server.Close)

	client := NewClient(fixture.server.Client(), "test/repo", "")
	client.APIURL = fixture.apiURL
	manager := Manager{
		Client:   client,
		Probe:    testProbe(),
		TempBase: t.TempDir(),
		PID:      func() int { return 424242 },
		AssetURL: fixture.assetURL,
	}

	request := testRequest(t, fixture, "")
	inspection, err := manager.Inspect(context.Background(), request)
	if err != nil {
		t.Fatalf("Inspect() error = %v", err)
	}
	_, err = manager.Stage(context.Background(), inspection)
	if err == nil {
		t.Fatal("Stage() error = nil, want extraction failure")
	}
	entries, readErr := os.ReadDir(manager.TempBase)
	if readErr != nil {
		t.Fatalf("read temp base: %v", readErr)
	}
	if len(entries) != 0 {
		t.Fatalf("Stage() left %d entries in temp root after extraction failure", len(entries))
	}
}

type fakeCommand struct {
	started chan struct{}
}

func (command *fakeCommand) SetStreams(io.Reader, io.Writer, io.Writer) {}
func (command *fakeCommand) Start() error {
	select {
	case command.started <- struct{}{}:
	default:
	}
	return nil
}
func (command *fakeCommand) Wait() error { return nil }

func TestManagerLaunchStartsHelperAndRetainsTempRoot(t *testing.T) {
	artifact := buildArtifact(t, "v1.1.0")
	fixture := newFixtureServer(t, "v1.1.0", artifact, buildTarGz(t, artifact))
	command := &fakeCommand{started: make(chan struct{}, 1)}
	manager := newTestManager(t, fixture, testProbe(), "v1.1.0")
	manager.Launcher = &Launcher{
		GOOS:     runtime.GOOS,
		Command:  func(string, ...string) Command { return command },
		Reporter: func(error) {},
	}

	request := testRequest(t, fixture, "")
	inspection, err := manager.Inspect(context.Background(), request)
	if err != nil {
		t.Fatalf("Inspect() error = %v", err)
	}
	prepared, err := manager.Stage(context.Background(), inspection)
	if err != nil {
		t.Fatalf("Stage() error = %v", err)
	}
	tempRoot := filepath.Dir(prepared.ManifestPath)

	if err := manager.Launch(prepared); err != nil {
		t.Fatalf("Launch() error = %v", err)
	}
	select {
	case <-command.started:
	default:
		t.Fatal("Launch() did not start the helper command")
	}
	if _, statErr := os.Stat(tempRoot); statErr != nil {
		t.Fatalf("Launch() removed temporary root %q: %v", tempRoot, statErr)
	}
}

func TestManagerStageRejectsAlreadyCurrent(t *testing.T) {
	artifact := buildArtifact(t, "v1.0.0")
	fixture := newFixtureServer(t, "v1.0.0", artifact, buildTarGz(t, artifact))
	manager := newTestManager(t, fixture, testProbe(), "v1.0.0")

	request := testRequest(t, fixture, "v1.0.0")
	inspection, err := manager.Inspect(context.Background(), request)
	if err != nil {
		t.Fatalf("Inspect() error = %v", err)
	}
	if !inspection.AlreadyCurrent {
		t.Fatal("Inspect() AlreadyCurrent = false, want true")
	}
	_, err = manager.Stage(context.Background(), inspection)
	if err == nil || !strings.Contains(err.Error(), "already current") {
		t.Fatalf("Stage() error = %v, want already current rejection", err)
	}
	if fixture.assetRequests.Load() != 0 {
		t.Fatalf("Stage() requested %d asset URLs after AlreadyCurrent", fixture.assetRequests.Load())
	}
}

func TestManagerErrorsDoNotLeakToken(t *testing.T) {
	artifact := buildArtifact(t, "v1.1.0")
	archiveBytes := buildTarGz(t, artifact)
	checksum := checksumLine(archiveBytes, artifact.ArchiveName)
	mux := http.NewServeMux()
	mux.HandleFunc("/releases/latest", func(writer http.ResponseWriter, _ *http.Request) {
		writer.WriteHeader(http.StatusInternalServerError)
	})
	fixture := &fixtureServer{}
	mux.HandleFunc("/assets/", func(writer http.ResponseWriter, request *http.Request) {
		fixture.assetRequests.Add(1)
		switch request.URL.Path {
		case "/assets/" + artifact.ArchiveName:
			_, _ = writer.Write(archiveBytes)
		case "/assets/" + artifact.ChecksumName:
			_, _ = io.WriteString(writer, checksum)
		default:
			http.NotFound(writer, request)
		}
	})
	fixture.server = httptest.NewServer(mux)
	t.Cleanup(fixture.server.Close)

	client := NewClient(fixture.server.Client(), "test/repo", "super-secret-token")
	client.APIURL = fixture.apiURL
	manager := Manager{
		Client:   client,
		Probe:    testProbe(),
		TempBase: t.TempDir(),
		PID:      func() int { return 424242 },
		AssetURL: fixture.assetURL,
	}

	_, err := manager.Inspect(context.Background(), testRequest(t, fixture, ""))
	if err == nil {
		t.Fatal("Inspect() error = nil, want HTTP failure")
	}
	if strings.Contains(err.Error(), "super-secret-token") {
		t.Fatalf("Inspect() error leaks token: %v", err)
	}
}

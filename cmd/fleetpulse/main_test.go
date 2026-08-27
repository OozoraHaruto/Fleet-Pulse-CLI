package main

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/haruto/fleetpulse/internal/token"
	"github.com/haruto/fleetpulse/internal/update"
)

func TestRunVersionPrintsBuildInformation(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := runVersion(nil, &stdout, &stderr, buildInfo{
		Version: "v1.2.3",
		Commit:  "0123456789abcdef",
		GOOS:    "linux",
		GOARCH:  "amd64",
	})

	if code != 0 {
		t.Fatalf("runVersion() exit code = %d, want 0; stderr = %s", code, stderr.String())
	}
	want := "FleetPulse v1.2.3\nCommit: 0123456789abcdef\nPlatform: linux/amd64\n"
	if stdout.String() != want {
		t.Fatalf("runVersion() stdout = %q, want %q", stdout.String(), want)
	}
}

func TestRunVersionPrintsDevelopmentBuildInformation(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := runVersion(nil, &stdout, &stderr, buildInfo{
		Version: "dev",
		Commit:  "unknown",
		GOOS:    "darwin",
		GOARCH:  "arm64",
	})

	if code != 0 {
		t.Fatalf("runVersion() exit code = %d, want 0; stderr = %s", code, stderr.String())
	}
	want := "FleetPulse dev\nCommit: unknown\nPlatform: darwin/arm64\n"
	if stdout.String() != want {
		t.Fatalf("runVersion() stdout = %q, want %q", stdout.String(), want)
	}
}

func TestRunVersionRejectsArguments(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := runVersion([]string{"extra"}, &stdout, &stderr, buildInfo{})
	if code != 2 {
		t.Fatalf("runVersion() exit code = %d, want 2", code)
	}
	if !strings.Contains(stderr.String(), "version command does not accept arguments") {
		t.Fatalf("runVersion() stderr = %q", stderr.String())
	}
}

func TestRunDispatchesVersion(t *testing.T) {
	previousVersion, previousCommit := version, commit
	version, commit = "v1.2.3", "0123456789abcdef"
	t.Cleanup(func() {
		version, commit = previousVersion, previousCommit
	})
	var stdout, stderr bytes.Buffer

	code := run([]string{"version"}, &stdout, &stderr)

	if code != 0 {
		t.Fatalf("run() exit code = %d, want 0; stderr = %s", code, stderr.String())
	}
	want := "FleetPulse v1.2.3\nCommit: 0123456789abcdef\nPlatform: " + runtime.GOOS + "/" + runtime.GOARCH + "\n"
	if stdout.String() != want {
		t.Fatalf("run() stdout = %q, want %q", stdout.String(), want)
	}
}

func TestRunTokenShowPrintsExistingToken(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token")
	want, _, err := token.EnsureFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer

	code := run([]string{"token", "show", "-token-file", path}, &stdout, &stderr)

	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr = %s", code, stderr.String())
	}
	if strings.TrimSpace(stdout.String()) != want {
		t.Fatalf("stdout = %q, want token", stdout.String())
	}
}

func TestRunTokenRotateReplacesToken(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token")
	first, _, err := token.EnsureFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer

	code := run([]string{"token", "rotate", "-token-file", path}, &stdout, &stderr)

	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr = %s", code, stderr.String())
	}
	second := strings.TrimSpace(stdout.String())
	if second == "" || second == first {
		t.Fatalf("rotated token = %q, first = %q", second, first)
	}
}

func TestRunConfigShowIncludesSafeDefaults(t *testing.T) {
	var stdout, stderr bytes.Buffer

	code := run([]string{"config", "show"}, &stdout, &stderr)

	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr = %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), `"addr": "0.0.0.0:35338"`) {
		t.Fatalf("config output missing default addr: %s", stdout.String())
	}
	if !strings.Contains(stdout.String(), `"auth_enabled": true`) {
		t.Fatalf("config output missing auth default: %s", stdout.String())
	}
}

func TestRunServePrintsStartupBanner(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	previousVersion := version
	version = "v-test"
	defer func() { version = previousVersion }()

	var stdout, stderr bytes.Buffer
	tokenPath := filepath.Join(t.TempDir(), "token")
	if _, _, err := token.EnsureFile(tokenPath); err != nil {
		t.Fatal(err)
	}

	code := run(
		[]string{
			"serve",
			"-addr", listener.Addr().String(),
			"-token-file", tokenPath,
		},
		&stdout,
		&stderr,
	)

	if code != 1 {
		t.Fatalf("exit code = %d, want listen failure; stderr = %s", code, stderr.String())
	}
	output := stderr.String()
	if !strings.Contains(output, "v-test") {
		t.Fatalf("startup output missing version: %s", output)
	}
	if !strings.Contains(output, "Fleet telemetry agent") {
		t.Fatalf("startup output missing banner tagline: %s", output)
	}
	if !strings.Contains(output, "fleetpulse listening on "+listener.Addr().String()) {
		t.Fatalf("startup output missing listening line: %s", output)
	}
	if stdout.Len() != 0 {
		t.Fatalf("stdout = %q, want no output", stdout.String())
	}
}

func TestRunDiagnoseDoesNotLeakToken(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token")
	secret, _, err := token.EnsureFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer

	code := run([]string{"diagnose", "-token-file", path}, &stdout, &stderr)

	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr = %s", code, stderr.String())
	}
	if strings.Contains(stdout.String(), secret) {
		t.Fatalf("diagnostics leaked token: %s", stdout.String())
	}
	if !strings.Contains(stdout.String(), `"token_file_present": true`) {
		t.Fatalf("diagnostics missing token file presence: %s", stdout.String())
	}
}

func TestRunServeRejectsNonLocalBindWithoutAuth(t *testing.T) {
	var stdout, stderr bytes.Buffer

	code := run([]string{"serve", "-addr", "0.0.0.0:8080", "-auth=false"}, &stdout, &stderr)

	if code == 0 {
		t.Fatal("exit code = 0, want validation failure")
	}
	if !strings.Contains(stderr.String(), "authentication is required") {
		t.Fatalf("stderr missing validation error: %s", stderr.String())
	}
}

func TestRunConfigShowLoadsFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fleetpulse.json")
	if err := os.WriteFile(path, []byte(`{"addr":"127.0.0.1:9090","auth_enabled":false}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer

	code := run([]string{"config", "show", "-config", path}, &stdout, &stderr)

	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr = %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), `"addr": "127.0.0.1:9090"`) {
		t.Fatalf("config output missing file addr: %s", stdout.String())
	}
}

type fakeUpdates struct {
	inspect func(context.Context, update.Request) (update.Inspection, error)
	stage   func(context.Context, update.Inspection) (update.Prepared, error)
	launch  func(update.Prepared) error
}

func (fake fakeUpdates) Inspect(ctx context.Context, request update.Request) (update.Inspection, error) {
	return fake.inspect(ctx, request)
}

func (fake fakeUpdates) Stage(ctx context.Context, inspection update.Inspection) (update.Prepared, error) {
	return fake.stage(ctx, inspection)
}

func (fake fakeUpdates) Launch(prepared update.Prepared) error {
	return fake.launch(prepared)
}

func updateInspection() update.Inspection {
	return update.Inspection{
		Request: update.Request{
			CurrentVersion: "v1.0.0",
			CurrentCommit:  "commit-old",
			GOOS:           "linux",
			GOARCH:         "amd64",
		},
		Release:      update.Release{Tag: "v1.1.0"},
		Installation: update.Installation{Mode: update.ModeStandalone, TargetPath: "/opt/fleetpulse"},
		Comparable:   true,
	}
}

func runUpdateWithFakes(args []string, stdin string, updates fakeUpdates) (int, string, string) {
	var stdout, stderr bytes.Buffer
	deps := commandDependencies{
		stdin:   strings.NewReader(stdin),
		build:   buildInfo{Version: "v1.0.0", Commit: "commit-old", GOOS: "linux", GOARCH: "amd64"},
		updates: updates,
	}
	code := runWithDependencies(append([]string{"update"}, args...), &stdout, &stderr, deps)
	return code, stdout.String(), stderr.String()
}

func TestRunUpdatePrintsVersionsAndPromptsBeforeStage(t *testing.T) {
	inspected := false
	updates := fakeUpdates{
		inspect: func(_ context.Context, request update.Request) (update.Inspection, error) {
			inspected = true
			inspection := updateInspection()
			inspection.Request = request
			return inspection, nil
		},
		stage: func(_ context.Context, _ update.Inspection) (update.Prepared, error) {
			return update.Prepared{ManifestPath: "/tmp/apply.manifest"}, nil
		},
		launch: func(update.Prepared) error { return nil },
	}

	code, stdout, stderr := runUpdateWithFakes(nil, "y\n", updates)

	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr = %s", code, stderr)
	}
	if !inspected {
		t.Fatal("Inspect was not called")
	}
	order := []string{
		"Current: v1.0.0 (commit-old)",
		"Latest: v1.1.0",
		"Platform: linux/amd64",
		"Installation: standalone",
		"Target: /opt/fleetpulse",
		"Proceed with update? [y/N]",
		"Downloaded release archive",
		"Verified SHA-256 checksum",
		"Prepared FleetPulse v1.1.0",
		"Update helper started; waiting for this process to exit",
	}
	previous := -1
	for _, line := range order {
		index := strings.Index(stdout, line)
		if index < 0 {
			t.Fatalf("stdout missing %q:\n%s", line, stdout)
		}
		if index < previous {
			t.Fatalf("stdout line %q out of order:\n%s", line, stdout)
		}
		previous = index
	}
}

func TestRunUpdateYesSkipsPrompt(t *testing.T) {
	updates := fakeUpdates{
		inspect: func(_ context.Context, _ update.Request) (update.Inspection, error) {
			return updateInspection(), nil
		},
		stage: func(_ context.Context, _ update.Inspection) (update.Prepared, error) {
			return update.Prepared{}, nil
		},
		launch: func(update.Prepared) error { return nil },
	}

	code, stdout, stderr := runUpdateWithFakes([]string{"-yes"}, "", updates)

	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr = %s", code, stderr)
	}
	if strings.Contains(stdout, "Proceed with update?") {
		t.Fatalf("stdout prompted despite -yes:\n%s", stdout)
	}
	if !strings.Contains(stdout, "Prepared FleetPulse v1.1.0") {
		t.Fatalf("stdout missing preparation milestone:\n%s", stdout)
	}
}

func TestRunUpdateDeclineExitsWithoutStaging(t *testing.T) {
	staged := false
	updates := fakeUpdates{
		inspect: func(_ context.Context, _ update.Request) (update.Inspection, error) {
			return updateInspection(), nil
		},
		stage: func(_ context.Context, _ update.Inspection) (update.Prepared, error) {
			staged = true
			return update.Prepared{}, nil
		},
		launch: func(update.Prepared) error { return nil },
	}

	code, stdout, stderr := runUpdateWithFakes(nil, "n\n", updates)

	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr = %s", code, stderr)
	}
	if staged {
		t.Fatal("Stage was called after decline")
	}
	if !strings.Contains(stdout, "Update cancelled") {
		t.Fatalf("stdout missing cancellation notice:\n%s", stdout)
	}
}

func TestRunUpdateEOFExitsWithoutStaging(t *testing.T) {
	staged := false
	updates := fakeUpdates{
		inspect: func(_ context.Context, _ update.Request) (update.Inspection, error) {
			return updateInspection(), nil
		},
		stage: func(_ context.Context, _ update.Inspection) (update.Prepared, error) {
			staged = true
			return update.Prepared{}, nil
		},
		launch: func(update.Prepared) error { return nil },
	}

	code, stdout, stderr := runUpdateWithFakes(nil, "", updates)

	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr = %s", code, stderr)
	}
	if staged {
		t.Fatal("Stage was called after EOF")
	}
	if !strings.Contains(stdout, "Update cancelled") {
		t.Fatalf("stdout missing cancellation notice:\n%s", stdout)
	}
}

func TestRunUpdateAlreadyCurrentSkipsPrompt(t *testing.T) {
	staged := false
	inspection := updateInspection()
	inspection.AlreadyCurrent = true
	updates := fakeUpdates{
		inspect: func(_ context.Context, _ update.Request) (update.Inspection, error) {
			return inspection, nil
		},
		stage: func(_ context.Context, _ update.Inspection) (update.Prepared, error) {
			staged = true
			return update.Prepared{}, nil
		},
		launch: func(update.Prepared) error { return nil },
	}

	code, stdout, stderr := runUpdateWithFakes(nil, "", updates)

	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr = %s", code, stderr)
	}
	if staged {
		t.Fatal("Stage was called when already current")
	}
	if !strings.Contains(stdout, "Already up to date") {
		t.Fatalf("stdout missing already-current notice:\n%s", stdout)
	}
	if strings.Contains(stdout, "Proceed with update?") {
		t.Fatalf("stdout prompted despite already current:\n%s", stdout)
	}
}

func TestRunUpdateDevelopmentBuildExplainsComparison(t *testing.T) {
	inspection := updateInspection()
	inspection.Request.CurrentVersion = "dev"
	inspection.Comparable = false
	updates := fakeUpdates{
		inspect: func(_ context.Context, _ update.Request) (update.Inspection, error) {
			return inspection, nil
		},
		stage: func(_ context.Context, _ update.Inspection) (update.Prepared, error) {
			return update.Prepared{}, nil
		},
		launch: func(update.Prepared) error { return nil },
	}

	code, stdout, stderr := runUpdateWithFakes([]string{"-yes"}, "", updates)

	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr = %s", code, stderr)
	}
	if !strings.Contains(stdout, "not a comparable semantic version") {
		t.Fatalf("stdout missing comparison explanation:\n%s", stdout)
	}
}

func TestRunUpdateRejectsMalformedVersionAsUsageError(t *testing.T) {
	updates := fakeUpdates{
		inspect: func(_ context.Context, _ update.Request) (update.Inspection, error) {
			t.Fatal("Inspect called for malformed version")
			return update.Inspection{}, nil
		},
	}

	code, _, stderr := runUpdateWithFakes([]string{"-version", "1.1.0"}, "", updates)

	if code != 2 {
		t.Fatalf("exit code = %d, want 2; stderr = %s", code, stderr)
	}
}

func TestRunUpdateInspectFailureIsOperationalError(t *testing.T) {
	staged := false
	updates := fakeUpdates{
		inspect: func(_ context.Context, _ update.Request) (update.Inspection, error) {
			return update.Inspection{}, errors.New("release lookup failed")
		},
		stage: func(_ context.Context, _ update.Inspection) (update.Prepared, error) {
			staged = true
			return update.Prepared{}, nil
		},
	}

	code, _, stderr := runUpdateWithFakes(nil, "y\n", updates)

	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr = %s", code, stderr)
	}
	if staged {
		t.Fatal("Stage was called after inspect failure")
	}
	if !strings.Contains(stderr, "release lookup failed") {
		t.Fatalf("stderr missing inspect error: %s", stderr)
	}
}

func TestRunUpdateStageFailureDoesNotLaunch(t *testing.T) {
	launched := false
	updates := fakeUpdates{
		inspect: func(_ context.Context, _ update.Request) (update.Inspection, error) {
			return updateInspection(), nil
		},
		stage: func(_ context.Context, _ update.Inspection) (update.Prepared, error) {
			return update.Prepared{}, errors.New("checksum mismatch")
		},
		launch: func(update.Prepared) error {
			launched = true
			return nil
		},
	}

	code, _, stderr := runUpdateWithFakes([]string{"-yes"}, "", updates)

	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr = %s", code, stderr)
	}
	if launched {
		t.Fatal("Launch was called after stage failure")
	}
	if !strings.Contains(stderr, "checksum mismatch") {
		t.Fatalf("stderr missing stage error: %s", stderr)
	}
}

func TestRunUpdateLaunchFailureIsOperationalError(t *testing.T) {
	updates := fakeUpdates{
		inspect: func(_ context.Context, _ update.Request) (update.Inspection, error) {
			return updateInspection(), nil
		},
		stage: func(_ context.Context, _ update.Inspection) (update.Prepared, error) {
			return update.Prepared{}, nil
		},
		launch: func(update.Prepared) error {
			return errors.New("helper launch failed")
		},
	}

	code, _, stderr := runUpdateWithFakes([]string{"-yes"}, "", updates)

	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr = %s", code, stderr)
	}
	if !strings.Contains(stderr, "helper launch failed") {
		t.Fatalf("stderr missing launch error: %s", stderr)
	}
}

func TestRunUpdateCaseInsensitiveYes(t *testing.T) {
	launched := false
	updates := fakeUpdates{
		inspect: func(_ context.Context, _ update.Request) (update.Inspection, error) {
			return updateInspection(), nil
		},
		stage: func(_ context.Context, _ update.Inspection) (update.Prepared, error) {
			return update.Prepared{}, nil
		},
		launch: func(update.Prepared) error {
			launched = true
			return nil
		},
	}

	code, _, stderr := runUpdateWithFakes(nil, "YES\n", updates)

	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr = %s", code, stderr)
	}
	if !launched {
		t.Fatal("Launch was not called after YES confirmation")
	}
}

func TestRunUpdateRejectsPositionalArguments(t *testing.T) {
	code, _, stderr := runUpdateWithFakes([]string{"extra"}, "", fakeUpdates{})
	if code != 2 {
		t.Fatalf("exit code = %d, want 2; stderr = %s", code, stderr)
	}
	if !strings.Contains(stderr, "positional arguments") {
		t.Fatalf("stderr missing positional argument error: %s", stderr)
	}
}

func TestRunUpdateUnknownFlagIsUsageError(t *testing.T) {
	code, _, stderr := runUpdateWithFakes([]string{"-bogus"}, "", fakeUpdates{})
	if code != 2 {
		t.Fatalf("exit code = %d, want 2; stderr = %s", code, stderr)
	}
	if !strings.Contains(stderr, "bogus") {
		t.Fatalf("stderr missing unknown flag error: %s", stderr)
	}
}

func TestRunDispatchesUpdateThroughDependencies(t *testing.T) {
	inspection := updateInspection()
	var stdout, stderr bytes.Buffer
	deps := commandDependencies{
		stdin: strings.NewReader("n\n"),
		build: buildInfo{Version: "v1.0.0", Commit: "commit-old", GOOS: runtime.GOOS, GOARCH: runtime.GOARCH},
		updates: fakeUpdates{
			inspect: func(_ context.Context, _ update.Request) (update.Inspection, error) {
				return inspection, nil
			},
			stage: func(_ context.Context, _ update.Inspection) (update.Prepared, error) {
				t.Fatal("Stage called after decline")
				return update.Prepared{}, nil
			},
		},
	}

	code := runWithDependencies([]string{"update"}, &stdout, &stderr, deps)

	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr = %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "Current: v1.0.0") {
		t.Fatalf("stdout missing current version:\n%s", stdout.String())
	}
}

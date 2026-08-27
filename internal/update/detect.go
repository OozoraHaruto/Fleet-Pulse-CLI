package update

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type Mode string

const (
	ModeDocker     Mode = "docker"
	ModeService    Mode = "service"
	ModeStandalone Mode = "standalone"
)

type Installation struct {
	Mode           Mode
	TargetPath     string
	ServiceName    string
	NeedsElevation bool
}

type Probe struct {
	Exists     func(string) bool
	ReadFile   func(string) ([]byte, error)
	Command    func(context.Context, string, ...string) ([]byte, error)
	Writable   func(string) bool
	CanReplace func(string) bool
	Resolve    func(string) (string, error)
}

func DefaultProbe() Probe {
	return Probe{
		Exists: func(name string) bool {
			_, err := os.Stat(name)
			return err == nil
		},
		ReadFile: os.ReadFile,
		Command: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			return exec.CommandContext(ctx, name, args...).CombinedOutput()
		},
		Writable:   directoryWritable,
		CanReplace: canReplace,
		Resolve:    filepath.EvalSymlinks,
	}
}

func directoryWritable(name string) (writable bool) {
	file, err := os.CreateTemp(name, ".fleetpulse-writable-*")
	if err != nil {
		return false
	}
	created := file.Name()
	defer func() {
		if err := os.Remove(created); err != nil {
			writable = false
		}
	}()
	return file.Close() == nil
}

func DetectInstallation(ctx context.Context, goos string, executablePath string, probe Probe) (Installation, error) {
	if err := validateProbe(probe); err != nil {
		return Installation{}, err
	}
	if goos != "linux" && goos != "darwin" && goos != "windows" {
		return Installation{}, fmt.Errorf("detect installation: unsupported operating system %q", goos)
	}
	if isContainer(goos, probe) {
		return Installation{Mode: ModeDocker}, nil
	}
	resolvedExecutable, err := resolvePath(executablePath, goos, probe.Resolve)
	if err != nil {
		return Installation{}, fmt.Errorf("detect installation: resolve current executable %q: %w", executablePath, err)
	}
	serviceName, servicePath, found, err := detectService(ctx, goos, probe)
	if err != nil {
		return Installation{}, err
	}
	if found {
		resolvedService, resolveErr := resolvePath(servicePath, goos, probe.Resolve)
		if resolveErr != nil {
			return Installation{}, fmt.Errorf("detect installation: resolve service executable %q: %w", servicePath, resolveErr)
		}
		if samePath(goos, resolvedExecutable, resolvedService) {
			return Installation{Mode: ModeService, TargetPath: resolvedService, ServiceName: serviceName, NeedsElevation: true}, nil
		}
	}
	installation := Installation{Mode: ModeStandalone, TargetPath: resolvedExecutable}
	installation.NeedsElevation = !probe.CanReplace(resolvedExecutable) || !probe.Writable(targetParent(goos, resolvedExecutable))
	return installation, nil
}

func validateProbe(probe Probe) error {
	if probe.Exists == nil || probe.ReadFile == nil || probe.Command == nil || probe.Writable == nil || probe.CanReplace == nil || probe.Resolve == nil {
		return fmt.Errorf("detect installation: incomplete probe")
	}
	return nil
}

func isContainer(goos string, probe Probe) bool {
	if goos != "linux" {
		return false
	}
	if probe.Exists("/.dockerenv") || probe.Exists("/run/.containerenv") {
		return true
	}
	contents, err := probe.ReadFile("/proc/1/cgroup")
	if err != nil {
		return false
	}
	cgroup := string(contents)
	return strings.Contains(cgroup, "/docker/") || strings.Contains(cgroup, "/kubepods/") || strings.Contains(cgroup, "/containerd/")
}

func detectService(ctx context.Context, goos string, probe Probe) (string, string, bool, error) {
	switch goos {
	case "linux":
		return detectSystemdService(ctx, probe)
	case "darwin":
		return detectLaunchdService(probe)
	case "windows":
		return detectWindowsService(ctx, probe)
	default:
		return "", "", false, fmt.Errorf("detect installation: unsupported operating system %q", goos)
	}
}

func resolvePath(name string, goos string, resolve func(string) (string, error)) (string, error) {
	cleaned, err := cleanTargetPath(goos, name)
	if err != nil {
		return "", err
	}
	resolved, err := resolve(cleaned)
	if err != nil {
		return "", err
	}
	if goos == "windows" {
		resolved, err = windowsResolverPath(resolved)
		if err != nil {
			return "", err
		}
	}
	return cleanTargetPath(goos, resolved)
}

func samePath(goos string, left string, right string) bool {
	if goos == "windows" {
		return strings.EqualFold(left, right)
	}
	return left == right
}

func cleanTargetPath(goos string, name string) (string, error) {
	if goos == "windows" {
		return cleanWindowsPath(name)
	}
	cleaned := filepath.Clean(name)
	if !filepath.IsAbs(cleaned) {
		return "", fmt.Errorf("path is not absolute")
	}
	return cleaned, nil
}

func targetParent(goos string, target string) string {
	if goos == "windows" {
		return windowsParent(target)
	}
	return filepath.Dir(target)
}

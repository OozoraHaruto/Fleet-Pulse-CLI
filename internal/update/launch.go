package update

import (
	"fmt"
	"io"
	"os/exec"
	"sync"
)

type Launcher struct {
	GOOS       string
	Command    func(string, ...string) Command
	Reporter   func(error)
	Stdin      io.Reader
	Stdout     io.Writer
	Stderr     io.Writer
	reporterMu sync.Mutex
}

type Command interface {
	SetStreams(io.Reader, io.Writer, io.Writer)
	Start() error
	Wait() error
}

type execCommand struct {
	command *exec.Cmd
}

func NewExecCommand(name string, args ...string) Command {
	return &execCommand{command: exec.Command(name, args...)}
}

func (command *execCommand) SetStreams(stdin io.Reader, stdout io.Writer, stderr io.Writer) {
	command.command.Stdin = stdin
	command.command.Stdout = stdout
	command.command.Stderr = stderr
}

func (command *execCommand) Start() error {
	return command.command.Start()
}

func (command *execCommand) Wait() error {
	return command.command.Wait()
}

func (launcher *Launcher) Start(manifestPath string, helperPath string, needsElevation bool) error {
	if launcher == nil {
		return fmt.Errorf("start update helper: nil launcher")
	}
	if launcher.Command == nil {
		return fmt.Errorf("start update helper: missing command factory")
	}
	if launcher.Reporter == nil {
		return fmt.Errorf("start update helper: missing reporter")
	}
	var name string
	var args []string
	switch launcher.GOOS {
	case "linux", "darwin":
		if needsElevation {
			name = "sudo"
			args = []string{"--", "sh", helperPath, manifestPath}
		} else {
			name = "sh"
			args = []string{helperPath, manifestPath}
		}
	case "windows":
		name = "powershell.exe"
		args = []string{"-NoProfile", "-ExecutionPolicy", "Bypass", "-File", helperPath, "-ManifestPath", manifestPath}
	default:
		return fmt.Errorf("start update helper: unsupported operating system %q", launcher.GOOS)
	}
	command := launcher.Command(name, args...)
	if command == nil {
		return fmt.Errorf("start update helper: command factory returned nil")
	}
	command.SetStreams(launcher.Stdin, launcher.Stdout, launcher.Stderr)
	if err := command.Start(); err != nil {
		return fmt.Errorf("start update helper: %w", err)
	}
	go func() {
		if err := command.Wait(); err != nil {
			launcher.reporterMu.Lock()
			launcher.Reporter(err)
			launcher.reporterMu.Unlock()
		}
	}()
	return nil
}

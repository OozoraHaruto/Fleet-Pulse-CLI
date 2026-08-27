package update

import (
	"bytes"
	"errors"
	"io"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestLauncherStartsPlatformCommandWithAttachedStreams(t *testing.T) {
	tests := map[string]struct {
		goos           string
		needsElevation bool
		wantName       string
		wantArgs       []string
	}{
		"Linux elevated": {goos: "linux", needsElevation: true, wantName: "sudo", wantArgs: []string{"--", "sh", "/stage/update-helper.sh", "/stage/apply.manifest"}},
		"Linux direct":   {goos: "linux", wantName: "sh", wantArgs: []string{"/stage/update-helper.sh", "/stage/apply.manifest"}},
		"macOS elevated": {goos: "darwin", needsElevation: true, wantName: "sudo", wantArgs: []string{"--", "sh", "/stage/update-helper.sh", "/stage/apply.manifest"}},
		"macOS direct":   {goos: "darwin", wantName: "sh", wantArgs: []string{"/stage/update-helper.sh", "/stage/apply.manifest"}},
		"Windows elevated": {
			goos: "windows", needsElevation: true, wantName: "powershell.exe",
			wantArgs: []string{"-NoProfile", "-ExecutionPolicy", "Bypass", "-File", "/stage/update-helper.sh", "-ManifestPath", "/stage/apply.manifest"},
		},
		"Windows direct": {
			goos: "windows", wantName: "powershell.exe",
			wantArgs: []string{"-NoProfile", "-ExecutionPolicy", "Bypass", "-File", "/stage/update-helper.sh", "-ManifestPath", "/stage/apply.manifest"},
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			stdin := strings.NewReader("input")
			stdout := &bytes.Buffer{}
			stderr := &bytes.Buffer{}
			command := newRecordingCommand()
			var gotName string
			var gotArgs []string
			launcher := Launcher{
				GOOS: tc.goos,
				Command: func(name string, args ...string) Command {
					gotName = name
					gotArgs = slices.Clone(args)
					return command
				},
				Reporter: func(error) {}, Stdin: stdin, Stdout: stdout, Stderr: stderr,
			}

			if err := launcher.Start("/stage/apply.manifest", "/stage/update-helper.sh", tc.needsElevation); err != nil {
				t.Fatalf("Launcher.Start() error = %v", err)
			}
			if gotName != tc.wantName || !slices.Equal(gotArgs, tc.wantArgs) {
				t.Errorf("Launcher.Start() command = %q %q, want %q %q", gotName, gotArgs, tc.wantName, tc.wantArgs)
			}
			if command.stdin != stdin || command.stdout != stdout || command.stderr != stderr {
				t.Errorf("Launcher.Start() streams = (%p, %p, %p), want (%p, %p, %p)", command.stdin, command.stdout, command.stderr, stdin, stdout, stderr)
			}
			if !command.started {
				t.Error("Launcher.Start() did not call Command.Start")
			}
			select {
			case <-command.waitCalled:
			case <-time.After(time.Second):
				t.Fatal("Launcher.Start() did not call Wait asynchronously")
			}
			if !command.startedBeforeWait {
				t.Error("Launcher.Start() called Wait before Start")
			}
			close(command.allowWait)
		})
	}
}

func TestLauncherReportsWaitErrorToReporterWithoutWritingStderr(t *testing.T) {
	waitErr := errors.New("wait failed")
	command := newRecordingCommand()
	command.waitErr = waitErr
	reported := make(chan error, 1)
	stderr := &bytes.Buffer{}
	launcher := Launcher{
		GOOS:     "linux",
		Command:  func(string, ...string) Command { return command },
		Reporter: func(err error) { reported <- err },
		Stderr:   stderr,
	}
	if err := launcher.Start("/stage/apply.manifest", "/stage/update-helper.sh", false); err != nil {
		t.Fatalf("Launcher.Start() error = %v", err)
	}
	close(command.allowWait)
	select {
	case got := <-reported:
		if !errors.Is(got, waitErr) {
			t.Fatalf("Launcher reported error = %v, want errors.Is(%v)", got, waitErr)
		}
	case <-time.After(time.Second):
		t.Fatal("Launcher did not report Wait error")
	}
	if stderr.Len() != 0 {
		t.Errorf("Launcher wrote wait error to stderr: %q", stderr.String())
	}
}

func TestLauncherSerializesReporterAcrossConcurrentStarts(t *testing.T) {
	const launches = 32
	reported := make(chan struct{}, launches)
	var active int
	launcher := Launcher{
		GOOS: "linux",
		Command: func(string, ...string) Command {
			command := newRecordingCommand()
			command.waitErr = errors.New("wait failed")
			close(command.allowWait)
			return command
		},
		Reporter: func(error) {
			active++
			runtime.Gosched()
			if active != 1 {
				t.Errorf("concurrent Reporter calls = %d, want 1", active)
			}
			active--
			reported <- struct{}{}
		},
	}
	var starts sync.WaitGroup
	for range launches {
		starts.Add(1)
		go func() {
			defer starts.Done()
			if err := launcher.Start("/stage/apply.manifest", "/stage/update-helper.sh", false); err != nil {
				t.Errorf("Launcher.Start() error = %v", err)
			}
		}()
	}
	starts.Wait()
	for range launches {
		select {
		case <-reported:
		case <-time.After(time.Second):
			t.Fatal("Launcher did not report every Wait error")
		}
	}
}

func TestLauncherRejectsNilReporter(t *testing.T) {
	launcher := Launcher{
		GOOS:    "linux",
		Command: func(string, ...string) Command { return newRecordingCommand() },
	}
	if err := launcher.Start("/stage/apply.manifest", "/stage/update-helper.sh", false); err == nil {
		t.Fatal("Launcher.Start() error = nil, want missing reporter error")
	}
}

func TestLauncherDoesNotReportStartError(t *testing.T) {
	startErr := errors.New("start failed")
	command := newRecordingCommand()
	command.startErr = startErr
	reported := make(chan error, 1)
	launcher := Launcher{
		GOOS:     "linux",
		Command:  func(string, ...string) Command { return command },
		Reporter: func(err error) { reported <- err },
	}
	if err := launcher.Start("/stage/apply.manifest", "/stage/update-helper.sh", false); !errors.Is(err, startErr) {
		t.Fatalf("Launcher.Start() error = %v, want errors.Is(%v)", err, startErr)
	}
	select {
	case got := <-reported:
		t.Fatalf("Launcher reported start error %v", got)
	case <-time.After(20 * time.Millisecond):
	}
}

func TestLauncherReturnsStartError(t *testing.T) {
	startErr := errors.New("start failed")
	command := newRecordingCommand()
	command.startErr = startErr
	launcher := Launcher{
		GOOS:     "linux",
		Command:  func(string, ...string) Command { return command },
		Reporter: func(error) {},
	}

	err := launcher.Start("/stage/apply.manifest", "/stage/update-helper.sh", false)
	if !errors.Is(err, startErr) {
		t.Fatalf("Launcher.Start() error = %v, want errors.Is(%v)", err, startErr)
	}
	if !command.started {
		t.Error("Launcher.Start() did not call Command.Start")
	}
	select {
	case <-command.waitCalled:
		t.Error("Launcher.Start() called Wait after start error")
	case <-time.After(20 * time.Millisecond):
	}
}

func TestLauncherRejectsUnsupportedPlatform(t *testing.T) {
	called := false
	launcher := Launcher{
		GOOS: "freebsd",
		Command: func(string, ...string) Command {
			called = true
			return newRecordingCommand()
		},
		Reporter: func(error) {},
	}
	if err := launcher.Start("/stage/apply.manifest", "/stage/update-helper.sh", false); err == nil {
		t.Fatal("Launcher.Start() error = nil, want unsupported platform error")
	}
	if called {
		t.Error("Launcher.Start() created command for unsupported platform")
	}
}

func TestLauncherRejectsMissingCommandFactory(t *testing.T) {
	launcher := Launcher{GOOS: "linux"}
	if err := launcher.Start("/stage/apply.manifest", "/stage/update-helper.sh", false); err == nil {
		t.Fatal("Launcher.Start() error = nil, want missing command factory error")
	}
}

func TestLauncherRejectsNilCommand(t *testing.T) {
	launcher := Launcher{GOOS: "linux", Command: func(string, ...string) Command { return nil }, Reporter: func(error) {}}
	if err := launcher.Start("/stage/apply.manifest", "/stage/update-helper.sh", false); err == nil {
		t.Fatal("Launcher.Start() error = nil, want nil command error")
	}
}

func TestNewExecCommandAttachesStreamsAndStarts(t *testing.T) {
	stdin := strings.NewReader("stream input\n")
	stdout := newSignalWriter()
	stderr := newSignalWriter()
	command := NewExecCommand("sh", "-c", "IFS= read -r line; printf '%s' \"$line\"; printf 'stream error' >&2")
	command.SetStreams(stdin, stdout, stderr)

	if err := command.Start(); err != nil {
		t.Fatalf("Command.Start() error = %v", err)
	}
	if err := command.Wait(); err != nil {
		t.Fatalf("Command.Wait() error = %v", err)
	}
	stdout.wait(t)
	stderr.wait(t)
	if got := stdout.String(); got != "stream input" {
		t.Errorf("command stdout = %q, want %q", got, "stream input")
	}
	if got := stderr.String(); got != "stream error" {
		t.Errorf("command stderr = %q, want %q", got, "stream error")
	}
}

type recordingCommand struct {
	stdin             io.Reader
	stdout            io.Writer
	stderr            io.Writer
	started           bool
	startedBeforeWait bool
	startErr          error
	waitErr           error
	waitCalled        chan struct{}
	allowWait         chan struct{}
}

func newRecordingCommand() *recordingCommand {
	return &recordingCommand{waitCalled: make(chan struct{}), allowWait: make(chan struct{})}
}

func (command *recordingCommand) SetStreams(stdin io.Reader, stdout io.Writer, stderr io.Writer) {
	command.stdin = stdin
	command.stdout = stdout
	command.stderr = stderr
}

func (command *recordingCommand) Start() error {
	command.started = true
	return command.startErr
}

func (command *recordingCommand) Wait() error {
	command.startedBeforeWait = command.started
	close(command.waitCalled)
	<-command.allowWait
	return command.waitErr
}

type signalWriter struct {
	mutex  sync.Mutex
	buffer bytes.Buffer
	done   chan struct{}
}

func newSignalWriter() *signalWriter {
	return &signalWriter{done: make(chan struct{}, 1)}
}

func (writer *signalWriter) Write(contents []byte) (int, error) {
	writer.mutex.Lock()
	written, err := writer.buffer.Write(contents)
	writer.mutex.Unlock()
	select {
	case writer.done <- struct{}{}:
	default:
	}
	return written, err
}

func (writer *signalWriter) String() string {
	writer.mutex.Lock()
	defer writer.mutex.Unlock()
	return writer.buffer.String()
}

func (writer *signalWriter) wait(t *testing.T) {
	t.Helper()
	select {
	case <-writer.done:
	case <-time.After(5 * time.Second):
		t.Fatal("command stream was not written")
	}
}

package update

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestClientResolveLatestStable(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/latest" {
			t.Errorf("request path = %q, want %q", request.URL.Path, "/latest")
		}
		if got := request.Header.Get("Accept"); got != "application/vnd.github+json" {
			t.Errorf("Accept header = %q, want %q", got, "application/vnd.github+json")
		}
		_, _ = io.WriteString(writer, `{"tag_name":"v1.2.3"}`)
	}))
	defer server.Close()

	client := NewClient(server.Client(), "owner/repository", "")
	client.APIURL = func(repository string, requestedVersion string) string {
		if repository != "owner/repository" {
			t.Errorf("repository = %q, want %q", repository, "owner/repository")
		}
		if requestedVersion != "" {
			t.Errorf("requestedVersion = %q, want empty", requestedVersion)
		}
		return server.URL + "/latest"
	}

	release, err := client.Resolve(context.Background(), "")
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if release.Tag != "v1.2.3" {
		t.Fatalf("Resolve() release = %#v, want tag %q", release, "v1.2.3")
	}
}

func TestClientResolveExactVersion(t *testing.T) {
	t.Run("matching tag", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			_, _ = io.WriteString(writer, `{"tag_name":"v1.2.3-ci.7"}`)
		}))
		defer server.Close()

		client := NewClient(server.Client(), "owner/repository", "")
		client.APIURL = func(repository string, requestedVersion string) string {
			if requestedVersion != "v1.2.3-ci.7" {
				t.Errorf("requestedVersion = %q, want %q", requestedVersion, "v1.2.3-ci.7")
			}
			return server.URL
		}

		release, err := client.Resolve(context.Background(), "v1.2.3-ci.7")
		if err != nil {
			t.Fatalf("Resolve() error = %v", err)
		}
		if release.Tag != "v1.2.3-ci.7" {
			t.Fatalf("Resolve() release = %#v, want tag %q", release, "v1.2.3-ci.7")
		}
	})

	t.Run("invalid tag makes no request", func(t *testing.T) {
		var requests atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			requests.Add(1)
		}))
		defer server.Close()

		client := NewClient(server.Client(), "owner/repository", "")
		client.APIURL = func(repository string, requestedVersion string) string {
			return server.URL
		}
		_, err := client.Resolve(context.Background(), "1.2.3")
		if err == nil {
			t.Fatal("Resolve() error = nil, want invalid-tag error")
		}
		if got := requests.Load(); got != 0 {
			t.Fatalf("request count = %d, want 0", got)
		}
	})
}

func TestClientResolveRejectsUnexpectedTag(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		_, _ = io.WriteString(writer, `{"tag_name":"v1.2.4"}`)
	}))
	defer server.Close()

	client := NewClient(server.Client(), "owner/repository", "")
	client.APIURL = func(repository string, requestedVersion string) string { return server.URL }
	_, err := client.Resolve(context.Background(), "v1.2.3")
	if err == nil {
		t.Fatal("Resolve() error = nil, want unexpected-tag error")
	}
	if !strings.Contains(err.Error(), "v1.2.4") || !strings.Contains(err.Error(), "v1.2.3") {
		t.Fatalf("Resolve() error = %q, want returned and requested tags", err)
	}
}

func TestClientResolveRejectsNonSuccessStatus(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.WriteHeader(http.StatusServiceUnavailable)
		_, _ = io.WriteString(writer, "response-body-token")
	}))
	defer server.Close()

	client := NewClient(server.Client(), "owner/repository", "")
	client.APIURL = func(repository string, requestedVersion string) string { return server.URL }
	_, err := client.Resolve(context.Background(), "")
	if err == nil {
		t.Fatal("Resolve() error = nil, want status error")
	}
	if !strings.Contains(err.Error(), "503 Service Unavailable") {
		t.Fatalf("Resolve() error = %q, want HTTP status", err)
	}
	if strings.Contains(err.Error(), "response-body-token") {
		t.Fatalf("Resolve() error = %q, want response body omitted", err)
	}
}

func TestClientResolveRejectsOversizedMetadata(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		_, _ = io.WriteString(writer, `{"tag_name":"v1.2.3","padding":"oversized"}`)
	}))
	defer server.Close()

	client := NewClient(server.Client(), "owner/repository", "")
	client.MaxMetadataBytes = 16
	client.APIURL = func(repository string, requestedVersion string) string { return server.URL }
	_, err := client.Resolve(context.Background(), "")
	if err == nil {
		t.Fatal("Resolve() error = nil, want metadata-size error")
	}
	if !strings.Contains(err.Error(), "16") {
		t.Fatalf("Resolve() error = %q, want byte limit", err)
	}
}

func TestClientResolveRespectsCancellation(t *testing.T) {
	requestStarted := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		close(requestStarted)
		<-request.Context().Done()
	}))
	defer server.Close()

	client := NewClient(server.Client(), "owner/repository", "")
	client.APIURL = func(repository string, requestedVersion string) string { return server.URL }
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() {
		_, err := client.Resolve(ctx, "")
		result <- err
	}()
	<-requestStarted
	cancel()
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatalf("Resolve() error = %v, want context.Canceled", err)
	}
}

func TestClientSendsTokenWithoutLeakingItInErrors(t *testing.T) {
	const token = "secret-test-token"
	var authorization string
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		authorization = request.Header.Get("Authorization")
		writer.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(writer, token)
	}))
	defer server.Close()

	client := NewClient(server.Client(), "owner/repository", token)
	client.APIURL = func(repository string, requestedVersion string) string { return server.URL }
	_, err := client.Resolve(context.Background(), "")
	if authorization != "Bearer "+token {
		t.Fatalf("Authorization header = %q, want bearer token", authorization)
	}
	if err == nil {
		t.Fatal("Resolve() error = nil, want status error")
	}
	if strings.Contains(err.Error(), token) {
		t.Fatalf("Resolve() error leaked token: %q", err)
	}
}

func TestClientDownloadWritesBoundedAsset(t *testing.T) {
	const contents = "bounded asset"
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		_, _ = io.WriteString(writer, contents)
	}))
	defer server.Close()

	destination := filepath.Join(t.TempDir(), "asset.tar.gz")
	client := NewClient(server.Client(), "owner/repository", "")
	client.MaxAssetBytes = int64(len(contents))
	if err := client.Download(context.Background(), server.URL, destination); err != nil {
		t.Fatalf("Download() error = %v", err)
	}
	got, err := os.ReadFile(destination)
	if err != nil {
		t.Fatalf("ReadFile(%q) error = %v", destination, err)
	}
	if string(got) != contents {
		t.Fatalf("downloaded contents = %q, want %q", got, contents)
	}
	info, err := os.Stat(destination)
	if err != nil {
		t.Fatalf("Stat(%q) error = %v", destination, err)
	}
	if gotMode := info.Mode().Perm(); gotMode != 0o600 {
		t.Fatalf("downloaded mode = %04o, want 0600", gotMode)
	}
}

func TestClientDownloadRemovesPartialDestination(t *testing.T) {
	tests := map[string]struct {
		status int
		body   string
		limit  int64
	}{
		"non-success status": {status: http.StatusBadGateway, body: "upstream-token", limit: 64},
		"oversized asset":    {status: http.StatusOK, body: "too large", limit: 3},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				writer.WriteHeader(tc.status)
				_, _ = io.WriteString(writer, tc.body)
			}))
			defer server.Close()

			destination := filepath.Join(t.TempDir(), "asset.tar.gz")
			client := NewClient(server.Client(), "owner/repository", "")
			client.MaxAssetBytes = tc.limit
			err := client.Download(context.Background(), server.URL, destination)
			if err == nil {
				t.Fatal("Download() error = nil, want error")
			}
			if _, statErr := os.Stat(destination); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("Stat(%q) error = %v, want os.ErrNotExist", destination, statErr)
			}
		})
	}
}

func TestClientDownloadCleansUpOperationalFailures(t *testing.T) {
	tests := map[string]struct {
		failure string
		wantOps string
	}{
		"request":   {failure: "request", wantOps: "close,remove"},
		"body read": {failure: "body", wantOps: "close,remove"},
		"sync":      {failure: "sync", wantOps: "sync,close,remove"},
		"close":     {failure: "close", wantOps: "sync,close,remove"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			failureErr := errors.New(tc.failure + " failure")
			operations := installDownloadFileFailures(t, tc.failure, failureErr, nil)
			client := NewClient(&http.Client{Transport: downloadRoundTripFunc(func(request *http.Request) (*http.Response, error) {
				if tc.failure == "request" {
					return nil, failureErr
				}
				body := io.ReadCloser(io.NopCloser(strings.NewReader("asset")))
				if tc.failure == "body" {
					body = &downloadFailingReadCloser{reader: strings.NewReader("partial"), err: failureErr}
				}
				return &http.Response{StatusCode: http.StatusOK, Status: "200 OK", Body: body, Header: make(http.Header)}, nil
			})}, "owner/repository", "")
			destination := filepath.Join(t.TempDir(), "asset.tar.gz")

			err := client.Download(context.Background(), "https://example.invalid/asset", destination)
			if !errors.Is(err, failureErr) {
				t.Fatalf("Download() error = %v, want wrapped %v", err, failureErr)
			}
			if got := strings.Join(*operations, ","); got != tc.wantOps {
				t.Fatalf("file operations = %q, want %q", got, tc.wantOps)
			}
			if _, statErr := os.Stat(destination); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("Stat(%q) error = %v, want os.ErrNotExist", destination, statErr)
			}
		})
	}
}

func TestClientDownloadReportsRemoveCleanupFailure(t *testing.T) {
	requestErr := errors.New("request failure")
	removeErr := errors.New("remove failure")
	operations := installDownloadFileFailures(t, "", nil, removeErr)
	client := NewClient(&http.Client{Transport: downloadRoundTripFunc(func(request *http.Request) (*http.Response, error) {
		return nil, requestErr
	})}, "owner/repository", "")
	destination := filepath.Join(t.TempDir(), "asset.tar.gz")

	err := client.Download(context.Background(), "https://example.invalid/asset", destination)
	if !errors.Is(err, requestErr) {
		t.Errorf("Download() error = %v, want wrapped %v", err, requestErr)
	}
	if !errors.Is(err, removeErr) {
		t.Errorf("Download() error = %v, want wrapped %v", err, removeErr)
	}
	if !strings.Contains(err.Error(), "cleanup") || !strings.Contains(err.Error(), destination) {
		t.Errorf("Download() error = %q, want cleanup failure and destination", err)
	}
	if got := strings.Join(*operations, ","); got != "close,remove" {
		t.Errorf("file operations = %q, want %q", got, "close,remove")
	}
	if _, statErr := os.Stat(destination); statErr != nil {
		t.Fatalf("Stat(%q) error = %v, want destination retained after remove failure", destination, statErr)
	}
	if removeFileErr := os.Remove(destination); removeFileErr != nil {
		t.Fatalf("Remove(%q) error = %v", destination, removeFileErr)
	}
}

type downloadRoundTripFunc func(request *http.Request) (*http.Response, error)

func (function downloadRoundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return function(request)
}

type downloadFailingReadCloser struct {
	reader io.Reader
	err    error
}

func (reader *downloadFailingReadCloser) Read(buffer []byte) (int, error) {
	read, err := reader.reader.Read(buffer)
	if err == io.EOF {
		return 0, reader.err
	}
	return read, err
}

func (reader *downloadFailingReadCloser) Close() error {
	return nil
}

type failingDownloadFile struct {
	*os.File
	syncErr    error
	closeErr   error
	operations *[]string
}

func (file *failingDownloadFile) Sync() error {
	*file.operations = append(*file.operations, "sync")
	if file.syncErr != nil {
		return file.syncErr
	}
	return file.File.Sync()
}

func (file *failingDownloadFile) Close() error {
	*file.operations = append(*file.operations, "close")
	return errors.Join(file.File.Close(), file.closeErr)
}

func installDownloadFileFailures(t *testing.T, failure string, failureErr error, removeErr error) *[]string {
	t.Helper()
	originalOpen := openDownloadFile
	originalRemove := removeDownloadFile
	t.Cleanup(func() {
		openDownloadFile = originalOpen
		removeDownloadFile = originalRemove
	})
	operations := new([]string)
	openDownloadFile = func(name string, flag int, permission os.FileMode) (downloadFile, error) {
		file, err := os.OpenFile(name, flag, permission)
		if err != nil {
			return nil, err
		}
		wrapped := &failingDownloadFile{File: file, operations: operations}
		if failure == "sync" {
			wrapped.syncErr = failureErr
		}
		if failure == "close" {
			wrapped.closeErr = failureErr
		}
		return wrapped, nil
	}
	removeDownloadFile = func(name string) error {
		*operations = append(*operations, "remove")
		if removeErr != nil {
			return removeErr
		}
		return os.Remove(name)
	}
	return operations
}

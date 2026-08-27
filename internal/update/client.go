package update

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"
)

type Release struct {
	Tag string
}

type Client struct {
	HTTPClient       *http.Client
	Repository       string
	Token            string
	MaxMetadataBytes int64
	MaxAssetBytes    int64
	APIURL           func(repository string, requestedVersion string) string
}

type downloadFile interface {
	io.Writer
	Sync() error
	Close() error
}

var openDownloadFile = func(name string, flag int, permission os.FileMode) (downloadFile, error) {
	return os.OpenFile(name, flag, permission)
}

var removeDownloadFile = os.Remove

func NewClient(httpClient *http.Client, repository string, token string) Client {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	return Client{
		HTTPClient:       httpClient,
		Repository:       repository,
		Token:            token,
		MaxMetadataBytes: 1 << 20,
		MaxAssetBytes:    256 << 20,
		APIURL:           ReleaseAPIURL,
	}
}

func (c Client) Resolve(ctx context.Context, requestedVersion string) (Release, error) {
	if requestedVersion != "" {
		if err := ValidateReleaseTag(requestedVersion); err != nil {
			return Release{}, fmt.Errorf("resolve release %q: %w", requestedVersion, err)
		}
	}
	if c.HTTPClient == nil {
		return Release{}, fmt.Errorf("resolve release: nil HTTP client")
	}
	if c.APIURL == nil {
		return Release{}, fmt.Errorf("resolve release: nil API URL builder")
	}
	if c.MaxMetadataBytes < 0 {
		return Release{}, fmt.Errorf("resolve release: invalid metadata limit %d", c.MaxMetadataBytes)
	}
	requestURL := c.APIURL(c.Repository, requestedVersion)
	if requestURL == "" {
		return Release{}, fmt.Errorf("resolve release: invalid repository or version")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, requestURL, nil)
	if err != nil {
		return Release{}, fmt.Errorf("resolve release: create request: %w", err)
	}
	request.Header.Set("Accept", "application/vnd.github+json")
	if c.Token != "" {
		request.Header.Set("Authorization", "Bearer "+c.Token)
	}
	response, err := c.HTTPClient.Do(request)
	if err != nil {
		return Release{}, fmt.Errorf("resolve release: request: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return Release{}, fmt.Errorf("resolve release: unexpected HTTP status %s", response.Status)
	}
	metadata, err := io.ReadAll(io.LimitReader(response.Body, c.MaxMetadataBytes+1))
	if err != nil {
		return Release{}, fmt.Errorf("resolve release: read metadata: %w", err)
	}
	if int64(len(metadata)) > c.MaxMetadataBytes {
		return Release{}, fmt.Errorf("resolve release: metadata exceeds %d bytes", c.MaxMetadataBytes)
	}
	var payload struct {
		Tag string `json:"tag_name"`
	}
	if err := json.Unmarshal(metadata, &payload); err != nil {
		return Release{}, fmt.Errorf("resolve release: decode metadata: %w", err)
	}
	if err := ValidateReleaseTag(payload.Tag); err != nil {
		return Release{}, fmt.Errorf("resolve release: returned tag %q: %w", payload.Tag, err)
	}
	if requestedVersion != "" && payload.Tag != requestedVersion {
		return Release{}, fmt.Errorf("resolve release: returned tag %q does not match requested tag %q", payload.Tag, requestedVersion)
	}
	return Release{Tag: payload.Tag}, nil
}

func (c Client) Download(ctx context.Context, sourceURL string, destination string) (err error) {
	if c.HTTPClient == nil {
		return fmt.Errorf("download asset: nil HTTP client")
	}
	if c.MaxAssetBytes < 0 {
		return fmt.Errorf("download asset: invalid asset limit %d", c.MaxAssetBytes)
	}
	file, err := openDownloadFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("download asset: create %q: %w", destination, err)
	}
	keep := false
	closed := false
	defer func() {
		if keep {
			return
		}
		if !closed {
			if closeErr := file.Close(); closeErr != nil {
				err = errors.Join(err, fmt.Errorf("download asset: cleanup close %q: %w", destination, closeErr))
			}
			closed = true
		}
		if removeErr := removeDownloadFile(destination); removeErr != nil {
			err = errors.Join(err, fmt.Errorf("download asset: cleanup remove %q: %w", destination, removeErr))
		}
	}()

	request, err := http.NewRequestWithContext(ctx, http.MethodGet, sourceURL, nil)
	if err != nil {
		return fmt.Errorf("download asset: create request: %w", err)
	}
	response, err := c.HTTPClient.Do(request)
	if err != nil {
		return fmt.Errorf("download asset: request: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return fmt.Errorf("download asset: unexpected HTTP status %s", response.Status)
	}
	written, err := io.Copy(file, io.LimitReader(response.Body, c.MaxAssetBytes+1))
	if err != nil {
		return fmt.Errorf("download asset: write %q: %w", destination, err)
	}
	if written > c.MaxAssetBytes {
		return fmt.Errorf("download asset: response exceeds %d bytes", c.MaxAssetBytes)
	}
	if err := file.Sync(); err != nil {
		return fmt.Errorf("download asset: sync %q: %w", destination, err)
	}
	if err := file.Close(); err != nil {
		closed = true
		return fmt.Errorf("download asset: close %q: %w", destination, err)
	}
	closed = true
	keep = true
	return nil
}

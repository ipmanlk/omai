package update

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/go-deltasync/zsync2"
	"golang.org/x/sys/unix"

	"omai/internal/appimage"
)

type Status string

const (
	StatusAvailable   Status = "available"
	StatusCurrent     Status = "current"
	StatusUnsupported Status = "unsupported"
	StatusBlocked     Status = "blocked"
	StatusFailed      Status = "failed"
)

const (
	maxControlFileBytes = 16 << 20
	maxUpdateBytes      = int64(512 << 20)
	maxRangeOverhead    = int64(1 << 20)
	maxUpdateBlocks     = int64(1 << 20)
	maxBlockSize        = 1 << 20
	minBlockSize        = 512
	maxRedirects        = 5

	// controlTimeout bounds the small metadata request. Downloads can be
	// hundreds of megabytes, so they get their own generous limit instead of
	// inheriting the control timeout.
	controlTimeout  = 30 * time.Second
	downloadTimeout = 30 * time.Minute
)

type CheckResult struct {
	Status        Status `json:"status"`
	ControlURL    string `json:"controlUrl,omitempty"`
	TargetURL     string `json:"targetUrl,omitempty"`
	Host          string `json:"host,omitempty"`
	TargetBytes   int64  `json:"targetBytes,omitempty"`
	InstalledSHA1 string `json:"installedSha1,omitempty"`
	AvailableSHA1 string `json:"availableSha1,omitempty"`
	Integrity     string `json:"integrity,omitempty"`
}

type DownloadResult struct {
	ControlURL string `json:"controlUrl,omitempty"`
	TargetURL  string `json:"targetUrl,omitempty"`
	Host       string `json:"host,omitempty"`
	Bytes      int64  `json:"bytes"`
	Integrity  string `json:"integrity,omitempty"`
}

type Provider interface {
	Check(ctx context.Context, installedPath string) (CheckResult, error)
	Download(ctx context.Context, installedPath, destination string) (DownloadResult, error)
}

// SupportsUpdateInformation reports whether embedded metadata selects the
// supported HTTPS zsync transport without making a network request.
func SupportsUpdateInformation(value string) bool {
	supported, _ := UpdateSupport(value)
	return supported
}

// UpdateSupport classifies embedded update information offline. A source is
// "blocked" when it is recognizable but violates the HTTPS-only policy; callers
// can report that distinctly from simply having no supported source.
func UpdateSupport(value string) (supported, blocked bool) {
	_, err := parseUpdateInformation(value)
	if err == nil {
		return true, false
	}
	return false, errors.Is(err, errBlockedSource)
}

type ZsyncProvider struct {
	client          *http.Client
	controlTimeout  time.Duration
	downloadTimeout time.Duration
}

func NewZsyncProvider(client *http.Client) *ZsyncProvider {
	if client == nil {
		client = &http.Client{}
	}
	return &ZsyncProvider{
		client:          client,
		controlTimeout:  controlTimeout,
		downloadTimeout: downloadTimeout,
	}
}

func (provider *ZsyncProvider) Check(ctx context.Context, installedPath string) (CheckResult, error) {
	image, err := appimage.Inspect(installedPath)
	if err != nil {
		return CheckResult{Status: StatusFailed}, err
	}
	if image.UpdateInformation == "" {
		return CheckResult{Status: StatusUnsupported}, nil
	}
	controlURL, err := parseUpdateInformation(image.UpdateInformation)
	if err != nil {
		if errors.Is(err, errBlockedSource) {
			return CheckResult{Status: StatusBlocked, ControlURL: controlURL}, nil
		}
		return CheckResult{Status: StatusUnsupported}, nil
	}
	control, finalControlURL, err := provider.fetchControl(ctx, controlURL)
	if err != nil {
		if errors.Is(err, errBlockedSource) {
			return CheckResult{Status: StatusBlocked, ControlURL: controlURL}, nil
		}
		if errors.Is(err, errUnsupportedControl) {
			return CheckResult{Status: StatusUnsupported, ControlURL: controlURL}, nil
		}
		return CheckResult{Status: StatusFailed, ControlURL: controlURL}, err
	}
	if control.SHA1Hex == "" {
		return CheckResult{
			Status:     StatusUnsupported,
			ControlURL: finalControlURL,
		}, nil
	}
	targets, err := zsync2.ResolveTargetURL(control, finalControlURL)
	if err != nil {
		return CheckResult{Status: StatusFailed, ControlURL: finalControlURL}, err
	}
	if len(targets) == 0 {
		return CheckResult{Status: StatusFailed, ControlURL: finalControlURL},
			errors.New("zsync control file does not specify a target URL")
	}
	for _, target := range targets {
		if err := validateHTTPSURL(target); err != nil {
			if errors.Is(err, errBlockedSource) {
				return CheckResult{
					Status:     StatusBlocked,
					ControlURL: finalControlURL,
					TargetURL:  target,
				}, nil
			}
			return CheckResult{Status: StatusFailed, ControlURL: finalControlURL, TargetURL: target}, err
		}
	}
	installedSHA1, err := digestSHA1(installedPath)
	if err != nil {
		return CheckResult{Status: StatusFailed, ControlURL: finalControlURL}, err
	}
	targetURL := targets[0]
	target, _ := url.Parse(targetURL)
	result := CheckResult{
		ControlURL:    finalControlURL,
		TargetURL:     targetURL,
		Host:          target.Host,
		TargetBytes:   control.Length,
		InstalledSHA1: installedSHA1,
		AvailableSHA1: strings.ToLower(control.SHA1Hex),
		Integrity:     "zsync SHA-1 verifies transfer integrity; publisher authenticity is not verified",
	}
	if strings.EqualFold(installedSHA1, control.SHA1Hex) {
		result.Status = StatusCurrent
	} else {
		result.Status = StatusAvailable
	}
	return result, nil
}

func (provider *ZsyncProvider) Download(ctx context.Context, installedPath, destination string) (DownloadResult, error) {
	image, err := appimage.Inspect(installedPath)
	if err != nil {
		return DownloadResult{}, err
	}
	controlURL, err := parseUpdateInformation(image.UpdateInformation)
	if err != nil {
		return DownloadResult{}, err
	}
	control, finalControlURL, err := provider.fetchControl(ctx, controlURL)
	if err != nil {
		return DownloadResult{}, err
	}
	if control.SHA1Hex == "" {
		return DownloadResult{}, errors.New("zsync control file has no supported SHA-1 file digest")
	}
	if control.Length <= 0 || control.Length > maxUpdateBytes {
		return DownloadResult{}, fmt.Errorf("zsync target size %d exceeds the supported limit", control.Length)
	}
	targets, err := zsync2.ResolveTargetURL(control, finalControlURL)
	if err != nil {
		return DownloadResult{}, err
	}
	if len(targets) == 0 {
		return DownloadResult{}, errors.New("zsync control file does not specify a target URL")
	}
	for _, target := range targets {
		if err := validateHTTPSURL(target); err != nil {
			return DownloadResult{}, err
		}
	}
	targetURL := targets[0]
	target, _ := url.Parse(targetURL)

	seedInfo, err := os.Stat(installedPath)
	if err != nil {
		return DownloadResult{}, fmt.Errorf("inspect installed update seed: %w", err)
	}
	if seedInfo.Size() > maxUpdateBytes {
		return DownloadResult{}, fmt.Errorf("installed seed exceeds the %d-byte zsync update limit", maxUpdateBytes)
	}
	seed, err := os.Open(installedPath)
	if err != nil {
		return DownloadResult{}, fmt.Errorf("open installed update seed: %w", err)
	}
	matcher := zsync2.NewMatcher(control)
	seedErr := matcher.FeedSeed(seed)
	closeErr := seed.Close()
	if err := errors.Join(seedErr, closeErr); err != nil {
		return DownloadResult{}, fmt.Errorf("match installed update seed: %w", err)
	}

	client, cancel := provider.requestClient(ctx, control.Length+maxRangeOverhead, provider.downloadTimeout)
	defer cancel()
	fetcher := zsync2.NewFetchClient()
	fetcher.HTTP = client
	if err := fetcher.FetchBlocksMulti(targets, control, matcher, matcher.MissingRanges()); err != nil {
		return DownloadResult{}, fmt.Errorf("download zsync update blocks: %w", err)
	}
	if matcher.AcceptedBlocks() != matcher.TotalBlocks() {
		return DownloadResult{}, fmt.Errorf("zsync update is incomplete: accepted %d of %d blocks",
			matcher.AcceptedBlocks(), matcher.TotalBlocks())
	}
	output := matcher.Out()
	if err := zsync2.VerifyFileHash(control, output); err != nil {
		return DownloadResult{}, fmt.Errorf("verify zsync update: %w", err)
	}
	if int64(len(output)) != control.Length {
		return DownloadResult{}, fmt.Errorf("zsync output length %d does not match expected %d", len(output), control.Length)
	}
	fileInfo, err := os.Lstat(destination)
	if err != nil {
		return DownloadResult{}, fmt.Errorf("inspect staged update destination: %w", err)
	}
	if !fileInfo.Mode().IsRegular() {
		return DownloadResult{}, errors.New("staged update destination is not a regular file")
	}
	fd, err := unix.Open(destination, unix.O_WRONLY|unix.O_TRUNC|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return DownloadResult{}, fmt.Errorf("open staged update destination: %w", err)
	}
	file := os.NewFile(uintptr(fd), destination)
	if _, err := file.Write(output); err != nil {
		_ = file.Close()
		return DownloadResult{}, fmt.Errorf("write staged zsync update: %w", err)
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return DownloadResult{}, fmt.Errorf("sync staged zsync update: %w", err)
	}
	if err := file.Close(); err != nil {
		return DownloadResult{}, fmt.Errorf("close staged zsync update: %w", err)
	}
	return DownloadResult{
		ControlURL: finalControlURL,
		TargetURL:  targetURL,
		Host:       target.Host,
		Bytes:      control.Length,
		Integrity:  "zsync SHA-1 verifies transfer integrity; publisher authenticity is not verified",
	}, nil
}

var (
	errBlockedSource      = errors.New("blocked update source")
	errUnsupportedControl = errors.New("unsupported zsync control file")
)

func parseUpdateInformation(value string) (string, error) {
	protocol, rawURL, ok := strings.Cut(strings.TrimSpace(value), "|")
	if !ok || protocol != "zsync" || rawURL == "" {
		return "", fmt.Errorf("unsupported AppImage update information %q", value)
	}
	if err := validateHTTPSURL(rawURL); err != nil {
		return rawURL, err
	}
	return rawURL, nil
}

func validateHTTPSURL(raw string) error {
	parsed, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("invalid update URL %q: %w", raw, err)
	}
	if parsed.Scheme != "https" || parsed.Host == "" {
		return errors.Join(errBlockedSource, fmt.Errorf("update URL must use HTTPS: %q", raw))
	}
	if parsed.User != nil {
		return errors.Join(errBlockedSource, fmt.Errorf("update URL must not contain credentials: %q", raw))
	}
	if parsed.Fragment != "" {
		return errors.Join(errBlockedSource, fmt.Errorf("update URL must not contain a fragment: %q", raw))
	}
	return nil
}

func (provider *ZsyncProvider) fetchControl(ctx context.Context, controlURL string) (*zsync2.ControlFile, string, error) {
	if err := validateHTTPSURL(controlURL); err != nil {
		return nil, "", err
	}
	ctx, cancel := context.WithTimeout(ctx, provider.controlTimeout)
	defer cancel()
	client, clientCancel := provider.requestClient(ctx, maxControlFileBytes+1, provider.controlTimeout)
	defer clientCancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, controlURL, nil)
	if err != nil {
		return nil, "", fmt.Errorf("create zsync control request: %w", err)
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, "", fmt.Errorf("fetch zsync control file: %w", err)
	}
	defer response.Body.Close()
	if err := validateHTTPSURL(response.Request.URL.String()); err != nil {
		return nil, "", err
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, "", fmt.Errorf("fetch zsync control file: server returned %s", response.Status)
	}
	if response.ContentLength > maxControlFileBytes {
		return nil, "", fmt.Errorf("zsync control file exceeds %d bytes", maxControlFileBytes)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxControlFileBytes+1))
	if err != nil {
		return nil, "", fmt.Errorf("read zsync control file: %w", err)
	}
	if len(data) > maxControlFileBytes {
		return nil, "", fmt.Errorf("zsync control file exceeds %d bytes", maxControlFileBytes)
	}
	if err := validateControlBounds(data); err != nil {
		return nil, "", err
	}
	control, err := zsync2.Read(bytes.NewReader(data))
	if err != nil {
		return nil, "", fmt.Errorf("parse zsync control file: %w", err)
	}
	return control, response.Request.URL.String(), nil
}

func validateControlBounds(data []byte) error {
	headerEnd := controlHeaderEnd(data)
	if headerEnd < 0 || headerEnd > 64<<10 {
		return errors.New("zsync control header is missing or exceeds 64 KiB")
	}
	var length int64 = -1
	var blockSize int64 = -1
	for _, line := range strings.Split(string(data[:headerEnd]), "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), ":")
		if !ok {
			continue
		}
		value = strings.TrimSpace(value)
		switch key {
		case "Length":
			length, _ = strconv.ParseInt(value, 10, 64)
		case "Blocksize":
			blockSize, _ = strconv.ParseInt(value, 10, 64)
		case "Z-Map2", "Z-URL":
			// Compressed targets are not supported by this provider. Reject
			// them before zsync2.Read, which allocates 4 * Z-Map2 bytes from
			// the untrusted header without first checking its payload length.
			return fmt.Errorf("%w: compressed zsync targets (%s) are not supported", errUnsupportedControl, key)
		}
	}
	if length <= 0 || length > maxUpdateBytes {
		return fmt.Errorf("zsync target size %d exceeds the supported update limit", length)
	}
	if blockSize < minBlockSize || blockSize > maxBlockSize || blockSize&(blockSize-1) != 0 {
		return fmt.Errorf("zsync block size %d is outside supported bounds", blockSize)
	}
	blocks := (length + blockSize - 1) / blockSize
	if blocks > maxUpdateBlocks {
		return fmt.Errorf("zsync target has %d blocks; maximum is %d", blocks, maxUpdateBlocks)
	}
	return nil
}

// controlHeaderEnd finds the blank line terminating the header, accepting
// both LF and CRLF control files.
func controlHeaderEnd(data []byte) int {
	lfEnd := bytes.Index(data, []byte("\n\n"))
	crlfEnd := bytes.Index(data, []byte("\r\n\r\n"))
	switch {
	case lfEnd < 0:
		if crlfEnd < 0 {
			return -1
		}
		return crlfEnd
	case crlfEnd < 0:
		return lfEnd
	case lfEnd <= crlfEnd:
		return lfEnd
	default:
		return crlfEnd
	}
}

func (provider *ZsyncProvider) requestClient(ctx context.Context, maxBodyBytes int64,
	timeout time.Duration) (*http.Client, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	base := provider.client.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	client := *provider.client
	client.Transport = limitedContextTransport{
		ctx:          ctx,
		base:         base,
		maxBodyBytes: maxBodyBytes,
	}
	client.Timeout = timeout
	client.CheckRedirect = func(request *http.Request, via []*http.Request) error {
		if len(via) >= maxRedirects {
			return errors.New("update URL exceeded the redirect limit")
		}
		if err := validateHTTPSURL(request.URL.String()); err != nil {
			return err
		}
		if len(via) != 0 && via[len(via)-1].URL.Scheme != "https" {
			return errors.Join(errBlockedSource, errors.New("refusing HTTPS-to-HTTP update redirect"))
		}
		return nil
	}
	return &client, cancel
}

type limitedContextTransport struct {
	ctx          context.Context
	base         http.RoundTripper
	maxBodyBytes int64
}

func (transport limitedContextTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	response, err := transport.base.RoundTrip(request.WithContext(transport.ctx))
	if err != nil {
		return nil, err
	}
	if response.ContentLength > transport.maxBodyBytes {
		_ = response.Body.Close()
		return nil, fmt.Errorf("update response exceeds %d bytes", transport.maxBodyBytes)
	}
	response.Body = &limitedReadCloser{
		ReadCloser: response.Body,
		remaining:  transport.maxBodyBytes,
	}
	return response, nil
}

type limitedReadCloser struct {
	io.ReadCloser
	remaining int64
}

func (reader *limitedReadCloser) Read(buffer []byte) (int, error) {
	if reader.remaining < 0 {
		return 0, errors.New("update response exceeded size limit")
	}
	if int64(len(buffer)) > reader.remaining+1 {
		buffer = buffer[:reader.remaining+1]
	}
	n, err := reader.ReadCloser.Read(buffer)
	reader.remaining -= int64(n)
	if reader.remaining < 0 {
		return n, errors.New("update response exceeded size limit")
	}
	return n, err
}

func digestSHA1(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("open installed AppImage for update check: %w", err)
	}
	defer file.Close()
	hash := sha1.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", fmt.Errorf("hash installed AppImage: %w", err)
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

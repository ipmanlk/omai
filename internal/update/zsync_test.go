package update

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/go-deltasync/zsync2"
)

func TestZsyncProviderCheckAndDownloadHTTPSUpdate(t *testing.T) {
	var server *httptest.Server
	var targetImage []byte
	handler := http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/app.zsync":
			control, err := makeControlFile(targetImage, server.URL+"/new.AppImage")
			if err != nil {
				http.Error(writer, err.Error(), http.StatusInternalServerError)
				return
			}
			writer.Header().Set("Content-Type", "application/octet-stream")
			_, _ = writer.Write(control)
		case "/new.AppImage":
			writer.WriteHeader(http.StatusOK) // Exercise safe full-file fallback.
			_, _ = writer.Write(targetImage)
		default:
			http.NotFound(writer, request)
		}
	})
	server = httptest.NewTLSServer(handler)
	defer server.Close()

	updateInfo := "zsync|" + server.URL + "/app.zsync"
	targetImage = makeType1AppImage(t, updateInfo)
	targetImage[16*2048+40] ^= 1
	installed := makeType1AppImage(t, updateInfo)
	installedPath := filepath.Join(t.TempDir(), "installed.AppImage")
	if err := os.WriteFile(installedPath, installed, 0o600); err != nil {
		t.Fatal(err)
	}
	provider := NewZsyncProvider(server.Client())
	check, err := provider.Check(t.Context(), installedPath)
	if err != nil {
		t.Fatalf("Check() error = %v", err)
	}
	if check.Status != StatusAvailable {
		t.Fatalf("Check() status = %q, want available", check.Status)
	}
	if check.Host == "" || check.TargetBytes != int64(len(targetImage)) {
		t.Errorf("Check() = %#v, want host and expected target size", check)
	}
	if !strings.Contains(check.Integrity, "authenticity is not verified") {
		t.Errorf("Check() integrity note = %q, want publisher-authenticity warning", check.Integrity)
	}

	destination, err := os.CreateTemp(t.TempDir(), "download-*.tmp")
	if err != nil {
		t.Fatal(err)
	}
	destinationPath := destination.Name()
	if err := destination.Close(); err != nil {
		t.Fatal(err)
	}
	download, err := provider.Download(t.Context(), installedPath, destinationPath)
	if err != nil {
		t.Fatalf("Download() error = %v", err)
	}
	got, err := os.ReadFile(destinationPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, targetImage) {
		t.Fatal("downloaded reconstruction differs from the target AppImage")
	}
	if download.Bytes != int64(len(targetImage)) || download.Host == "" {
		t.Errorf("Download() result = %#v, want byte count and host", download)
	}

	if err := os.WriteFile(installedPath, targetImage, 0o600); err != nil {
		t.Fatal(err)
	}
	check, err = provider.Check(t.Context(), installedPath)
	if err != nil {
		t.Fatalf("Check(current) error = %v", err)
	}
	if check.Status != StatusCurrent {
		t.Errorf("Check(current) status = %q, want current", check.Status)
	}
}

func TestParseUpdateInformationEnforcesHTTPS(t *testing.T) {
	for name, test := range map[string]struct {
		value   string
		blocked bool
	}{
		"plain HTTP":      {value: "zsync|http://updates.example/app.zsync", blocked: true},
		"embedded creds":  {value: "zsync|https://user:pass@updates.example/app.zsync", blocked: true},
		"malformed HTTPS": {value: "zsync|https://[::1"},
		"unsupported":     {value: "gh-releases-zsync|owner|repo|latest|App.AppImage"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := parseUpdateInformation(test.value)
			if test.blocked && !errors.Is(err, errBlockedSource) {
				t.Fatalf("parseUpdateInformation() error = %v, want blocked-source error", err)
			}
			if !test.blocked && err == nil {
				t.Fatal("parseUpdateInformation() error = nil, want rejection")
			}
		})
	}

	supported, blocked := UpdateSupport("zsync|https://[::1")
	if supported || blocked {
		t.Errorf("UpdateSupport(malformed) = (supported %t, blocked %t), want unsupported", supported, blocked)
	}
}

func TestZsyncProviderClassifiesEmbeddedUpdateSources(t *testing.T) {
	tests := []struct {
		name   string
		info   string
		status Status
	}{
		{name: "malformed URL", info: "zsync|https://[::1", status: StatusUnsupported},
		{name: "plain HTTP", info: "zsync|http://updates.example/app.zsync", status: StatusBlocked},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			image := makeType1AppImage(t, test.info)
			path := filepath.Join(t.TempDir(), "source.AppImage")
			if err := os.WriteFile(path, image, 0o600); err != nil {
				t.Fatal(err)
			}
			result, err := NewZsyncProvider(nil).Check(t.Context(), path)
			if err != nil {
				t.Fatalf("Check() error = %v", err)
			}
			if result.Status != test.status {
				t.Errorf("Check() status = %q, want %q", result.Status, test.status)
			}
		})
	}
}

func TestZsyncProviderBlocksInsecureRedirect(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		http.Redirect(writer, request, "http://updates.example/app.zsync", http.StatusFound)
	}))
	defer server.Close()
	image := makeType1AppImage(t, "zsync|"+server.URL+"/redirect")
	path := filepath.Join(t.TempDir(), "redirect.AppImage")
	if err := os.WriteFile(path, image, 0o600); err != nil {
		t.Fatal(err)
	}
	result, err := NewZsyncProvider(server.Client()).Check(t.Context(), path)
	if err != nil {
		t.Fatalf("Check(redirect) error = %v, want blocked status", err)
	}
	if result.Status != StatusBlocked {
		t.Errorf("Check(redirect) status = %q, want blocked", result.Status)
	}
}

func TestValidateControlBoundsRejectsOversizedAndMalformedTargets(t *testing.T) {
	tests := []struct {
		name  string
		input string
	}{
		{name: "zero length", input: "zsync: 0.6\nBlocksize: 2048\nLength: 0\n\n"},
		{name: "non power-of-two blocksize", input: "zsync: 0.6\nBlocksize: 1\nLength: 10\n\n"},
		{name: "oversized target", input: fmt.Sprintf("zsync: 0.6\nBlocksize: 512\nLength: %d\n\n", maxUpdateBytes+1)},
		{name: "missing header terminator", input: "zsync: 0.6\nBlocksize: 512\nLength: 10\n"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if err := validateControlBounds([]byte(test.input)); err == nil {
				t.Fatal("validateControlBounds() error = nil, want rejection")
			}
		})
	}
}

func TestValidateControlBoundsAcceptsSupportedTargets(t *testing.T) {
	for name, input := range map[string]string{
		"LF":   "zsync: 0.6\nBlocksize: 512\nLength: 1024\n\n",
		"CRLF": "zsync: 0.6\r\nBlocksize: 512\r\nLength: 1024\r\n\r\n",
	} {
		t.Run(name, func(t *testing.T) {
			if err := validateControlBounds([]byte(input)); err != nil {
				t.Errorf("validateControlBounds() error = %v", err)
			}
		})
	}
}

func TestValidateControlBoundsRejectsUnboundedCompressedHeaders(t *testing.T) {
	for _, header := range []string{
		"Z-Map2: 2000000000\n",
		"Z-URL: https://updates.example/app.gz\n",
		"zsync2: 1.0\nHash-Algorithm: BLAKE3\nZ-Map2: 2000000000\n",
	} {
		input := "zsync: 0.6\nBlocksize: 512\nLength: 1024\n" + header + "\n"
		err := validateControlBounds([]byte(input))
		if !errors.Is(err, errUnsupportedControl) {
			t.Errorf("validateControlBounds(%q) error = %v, want unsupported-control error", header, err)
		}
	}
}

func TestZsyncProviderReportsCompressedControlAsUnsupported(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(writer,
			"zsync: 0.6\nBlocksize: 512\nLength: 1024\nZ-Map2: 2000000000\n\n")
	}))
	defer server.Close()
	image := makeType1AppImage(t, "zsync|"+server.URL+"/app.zsync")
	path := filepath.Join(t.TempDir(), "compressed.AppImage")
	if err := os.WriteFile(path, image, 0o600); err != nil {
		t.Fatal(err)
	}
	result, err := NewZsyncProvider(server.Client()).Check(t.Context(), path)
	if err != nil {
		t.Fatalf("Check() error = %v, want unsupported status without an error", err)
	}
	if result.Status != StatusUnsupported {
		t.Errorf("Check() status = %q, want unsupported", result.Status)
	}
}

func makeControlFile(target []byte, targetURL string) ([]byte, error) {
	control, err := zsync2.Make(bytes.NewReader(target), int64(len(target)), 512, "new.AppImage", time.Time{}, []string{targetURL})
	if err != nil {
		return nil, err
	}
	var output bytes.Buffer
	if err := control.Write(&output); err != nil {
		return nil, err
	}
	return output.Bytes(), nil
}

func makeType1AppImage(t *testing.T, updateInfo string) []byte {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(executable)
	if err != nil {
		t.Fatal(err)
	}
	copy(data[8:11], []byte{'A', 'I', 1})
	const descriptorOffset = 16 * 2048
	const descriptorSize = 2048
	if len(data) < descriptorOffset+descriptorSize {
		data = append(data, make([]byte, descriptorOffset+descriptorSize-len(data))...)
	}
	descriptor := data[descriptorOffset : descriptorOffset+descriptorSize]
	copy(descriptor[:7], []byte{1, 'C', 'D', '0', '0', '1', 1})
	binary.LittleEndian.PutUint16(descriptor[128:130], 2048)
	binary.BigEndian.PutUint16(descriptor[130:132], 2048)
	copy(descriptor[883:], append([]byte(updateInfo), 0))
	if runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64" {
		t.Fatalf("unsupported test architecture %q", runtime.GOARCH)
	}
	return data
}

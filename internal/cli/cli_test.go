package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"omai/internal/config"
)

func TestHelpAndVersionDoNotRequireHome(t *testing.T) {
	t.Setenv("HOME", "")
	var stdout, stderr bytes.Buffer

	if code := Run([]string{"--help"}, &stdout, &stderr, "test-version"); code != ExitSuccess {
		t.Fatalf("Run(--help) exit code = %d, want %d; stderr=%q", code, ExitSuccess, stderr.String())
	}
	if !strings.Contains(stdout.String(), "Usage: omai") {
		t.Errorf("help output = %q, want usage", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	if code := Run([]string{"--version"}, &stdout, &stderr, "test-version"); code != ExitSuccess {
		t.Fatalf("Run(--version) exit code = %d, want %d; stderr=%q", code, ExitSuccess, stderr.String())
	}
	if got := strings.TrimSpace(stdout.String()); got != "omai test-version" {
		t.Errorf("version output = %q, want %q", got, "omai test-version")
	}
}

func TestUnknownCommandReturnsUsageError(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := Run([]string{"not-a-command"}, &stdout, &stderr, "dev"); code != ExitUsage {
		t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
	}
	if !strings.Contains(stderr.String(), "unknown command") || !strings.Contains(stderr.String(), "--help") {
		t.Errorf("stderr = %q, want concise unknown-command guidance", stderr.String())
	}
}

func TestMissingOrInvalidArgumentsReturnUsageWithoutHome(t *testing.T) {
	t.Setenv("HOME", "")
	for _, args := range [][]string{
		{"install"},
		{"open"},
		{"info"},
		{"remove"},
		{"update"},
		{"list", "--unexpected"},
		{"config", "set"},
	} {
		t.Run(strings.Join(args, "_"), func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := Run(args, &stdout, &stderr, "dev"); code != ExitUsage {
				t.Fatalf("Run(%v) exit code = %d, want usage error; stderr=%q", args, code, stderr.String())
			}
		})
	}
}

func TestConfigInitShowAndSetUseResolvedXDGConfigPath(t *testing.T) {
	home := t.TempDir()
	configHome := filepath.Join(home, "cfg")
	setEnvironment(t, map[string]string{
		"HOME":            home,
		"XDG_CONFIG_HOME": configHome,
	})
	var stdout, stderr bytes.Buffer

	if code := Run([]string{"config", "init"}, &stdout, &stderr, "dev"); code != ExitSuccess {
		t.Fatalf("config init exit code = %d; stderr=%q", code, stderr.String())
	}
	path := filepath.Join(configHome, "omai", "config.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("config file missing: %v", err)
	}
	var got config.Config
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("config file is invalid JSON: %v", err)
	}
	if got.Install.Mode != "move" || !got.Desktop.MenuEntry || !got.Desktop.DesktopShortcut {
		t.Errorf("initialized config = %#v, want default config", got)
	}

	stdout.Reset()
	stderr.Reset()
	if code := Run([]string{"config", "set", "install.mode", "copy"}, &stdout, &stderr, "dev"); code != ExitSuccess {
		t.Fatalf("config set exit code = %d; stderr=%q", code, stderr.String())
	}
	got, err = config.Load(path)
	if err != nil {
		t.Fatalf("load updated config: %v", err)
	}
	if got.Install.Mode != "copy" {
		t.Errorf("install.mode = %q, want copy", got.Install.Mode)
	}

	stdout.Reset()
	stderr.Reset()
	if code := Run([]string{"config", "show"}, &stdout, &stderr, "dev"); code != ExitSuccess {
		t.Fatalf("config show exit code = %d; stderr=%q", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), configHome) || !strings.Contains(stdout.String(), `"mode": "copy"`) {
		t.Errorf("config show output = %q, want paths and effective JSON", stdout.String())
	}
}

func TestConfigInitDoesNotOverwriteExistingFile(t *testing.T) {
	home := t.TempDir()
	setEnvironment(t, map[string]string{"HOME": home})
	path := filepath.Join(home, ".config", "omai", "config.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	contents := []byte(`{"schemaVersion":1,"install":{"mode":"copy"}}`)
	if err := os.WriteFile(path, contents, 0o600); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	if code := Run([]string{"config", "init"}, &stdout, &stderr, "dev"); code != ExitSuccess {
		t.Fatalf("config init exit code = %d; stderr=%q", code, stderr.String())
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(contents) {
		t.Errorf("config init replaced existing contents: got %q, want %q", got, contents)
	}
}

func setEnvironment(t *testing.T, values map[string]string) {
	t.Helper()
	for _, key := range []string{"XDG_DATA_HOME", "XDG_CONFIG_HOME", "XDG_STATE_HOME"} {
		t.Setenv(key, "")
	}
	for key, value := range values {
		t.Setenv(key, value)
	}
}

package cli

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"omai/internal/appimage"
	"omai/internal/config"
	"omai/internal/manager"
	"omai/internal/update"
)

func TestCLIInstallInventoryExplicitUpdateAndRemove(t *testing.T) {
	home := t.TempDir()
	dataHome := filepath.Join(home, "data")
	setEnvironment(t, map[string]string{
		"HOME":            home,
		"XDG_DATA_HOME":   dataHome,
		"XDG_CONFIG_HOME": filepath.Join(home, "config"),
		"XDG_STATE_HOME":  filepath.Join(home, "state"),
	})
	source := makeCLIType1AppImage(t, "zsync|http://updates.example/app.zsync")
	image, err := appimage.Inspect(source)
	if err != nil {
		t.Fatal(err)
	}
	if image.UpdateInformation != "zsync|http://updates.example/app.zsync" {
		t.Fatalf("fixture update information = %q", image.UpdateInformation)
	}
	var stdout, stderr bytes.Buffer

	if code := Run([]string{"install", "--copy", "--no-desktop-shortcut", source}, &stdout, &stderr, "test"); code != ExitSuccess {
		t.Fatalf("install exit code = %d; stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
	if _, err := os.Stat(source); err != nil {
		t.Fatalf("--copy removed the source: %v", err)
	}

	stdout.Reset()
	stderr.Reset()
	if code := Run([]string{"list", "--json"}, &stdout, &stderr, "test"); code != ExitSuccess {
		t.Fatalf("list exit code = %d; stderr=%q", code, stderr.String())
	}
	var items []manager.InventoryItem
	if err := json.Unmarshal(stdout.Bytes(), &items); err != nil {
		t.Fatalf("list JSON decode: %v; output=%q", err, stdout.String())
	}
	if len(items) != 1 || !items[0].PayloadExists || !items[0].PayloadIntact {
		t.Fatalf("list inventory = %#v, want one intact managed image", items)
	}
	if !items[0].RemoteUpdateBlocked || items[0].RemoteUpdateSupported {
		t.Errorf("inventory update capability = (supported %t, blocked %t), want blocked",
			items[0].RemoteUpdateSupported, items[0].RemoteUpdateBlocked)
	}

	stdout.Reset()
	stderr.Reset()
	if code := Run([]string{"list"}, &stdout, &stderr, "test"); code != ExitSuccess {
		t.Fatalf("list exit code = %d; stderr=%q", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "LOCATION") || !strings.Contains(stdout.String(), "blocked") ||
		!strings.Contains(stdout.String(), items[0].PayloadPath) {
		t.Errorf("human list output lacks location or blocked status:\n%s", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	if code := Run([]string{"info", items[0].Manifest.CommandName}, &stdout, &stderr, "test"); code != ExitSuccess {
		t.Fatalf("info by command exit code = %d; stderr=%q", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), items[0].Manifest.ID) {
		t.Errorf("info output %q does not include stable ID %q", stdout.String(), items[0].Manifest.ID)
	}
	if !strings.Contains(stdout.String(), "blocked by the HTTPS-only policy") {
		t.Errorf("info did not distinguish the blocked source:\n%s", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	if code := Run([]string{"check-updates", "--json", items[0].Manifest.ID}, &stdout, &stderr, "test"); code != ExitFailure {
		t.Fatalf("blocked check exit code = %d, want failure; stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
	var checks []struct {
		ID     string        `json:"id"`
		Status update.Status `json:"status"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &checks); err != nil {
		t.Fatalf("check-updates JSON decode: %v; output=%q", err, stdout.String())
	}
	if len(checks) != 1 || checks[0].Status != update.StatusBlocked {
		t.Errorf("check-updates JSON = %#v, want blocked status", checks)
	}

	stdout.Reset()
	stderr.Reset()
	if code := Run([]string{"update", "--all", "--json"}, &stdout, &stderr, "test"); code != ExitFailure {
		t.Fatalf("blocked update-all exit code = %d, want failure; stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
	var appliedChecks []struct {
		Status update.Status `json:"status"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &appliedChecks); err != nil {
		t.Fatalf("update --json decode: %v; output=%q", err, stdout.String())
	}
	foundBlocked := false
	for _, applied := range appliedChecks {
		if applied.Status == update.StatusBlocked {
			foundBlocked = true
		}
	}
	if !foundBlocked {
		t.Errorf("update --all --json = %#v, want a blocked check result", appliedChecks)
	}

	stdout.Reset()
	stderr.Reset()
	if code := Run([]string{"remove", "--yes", items[0].Manifest.ID}, &stdout, &stderr, "test"); code != ExitSuccess {
		t.Fatalf("remove exit code = %d; stderr=%q", code, stderr.String())
	}
	if _, err := os.Stat(items[0].PayloadPath); !os.IsNotExist(err) {
		t.Errorf("removed payload remains, stat error = %v", err)
	}
}

func TestUpdateExitCodeIsConsistentForUnsupportedApp(t *testing.T) {
	home := t.TempDir()
	setEnvironment(t, map[string]string{
		"HOME":            home,
		"XDG_DATA_HOME":   filepath.Join(home, "data"),
		"XDG_CONFIG_HOME": filepath.Join(home, "config"),
		"XDG_STATE_HOME":  filepath.Join(home, "state"),
	})
	source := makeCLIType1AppImage(t, "")
	var stdout, stderr bytes.Buffer
	if code := Run([]string{"install", "--copy", "--no-desktop-shortcut", source}, &stdout, &stderr, "test"); code != ExitSuccess {
		t.Fatalf("install exit code = %d; stderr=%q", code, stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	if code := Run([]string{"list", "--json"}, &stdout, &stderr, "test"); code != ExitSuccess {
		t.Fatalf("list exit code = %d; stderr=%q", code, stderr.String())
	}
	var items []manager.InventoryItem
	if err := json.Unmarshal(stdout.Bytes(), &items); err != nil || len(items) != 1 {
		t.Fatalf("list = %#v, error = %v", items, err)
	}
	id := items[0].Manifest.ID

	stdout.Reset()
	stderr.Reset()
	if code := Run([]string{"update", id}, &stdout, &stderr, "test"); code != ExitFailure {
		t.Errorf("human update exit code = %d, want failure; stderr=%q", code, stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	if code := Run([]string{"update", "--json", id}, &stdout, &stderr, "test"); code != ExitFailure {
		t.Errorf("JSON update exit code = %d, want failure; stdout=%q", code, stdout.String())
	}
}

func TestNonInteractiveOpenRequiresAnExplicitActionWithoutMutation(t *testing.T) {
	home := t.TempDir()
	setEnvironment(t, map[string]string{"HOME": home})
	source := makeCLIType1AppImage(t, "")
	if err := os.Chmod(source, 0o640); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := RunWithInput([]string{"open", source}, strings.NewReader("1\n"), &stdout, &stderr, "test"); code != ExitUsage {
		t.Fatalf("open exit code = %d, want usage error; stderr=%q", code, stderr.String())
	}
	if info, err := os.Stat(source); err != nil || info.Mode().Perm() != 0o640 {
		t.Errorf("non-interactive open changed source: mode=%v error=%v", info, err)
	}
	if !strings.Contains(stderr.String(), "--install-and-run") || !strings.Contains(stderr.String(), "--run-once") {
		t.Errorf("non-interactive open error lacks explicit-action guidance: %q", stderr.String())
	}
}

func TestConfigDesktopShortcutReconciliationPreservesPerAppOptOut(t *testing.T) {
	home := t.TempDir()
	dataHome := filepath.Join(home, "data")
	if err := os.Mkdir(filepath.Join(home, "Desktop"), 0o700); err != nil {
		t.Fatal(err)
	}
	setEnvironment(t, map[string]string{
		"HOME":            home,
		"XDG_DATA_HOME":   dataHome,
		"XDG_CONFIG_HOME": filepath.Join(home, "config"),
		"XDG_STATE_HOME":  filepath.Join(home, "state"),
	})
	optedOutSource := makeCLIType1AppImageNamed(t, "Opted Out.AppImage", "")
	defaultSource := makeCLIType1AppImageNamed(t, "Default Shortcut.AppImage",
		"zsync|https://updates.example/default-shortcut.zsync")
	var stdout, stderr bytes.Buffer
	for _, args := range [][]string{
		{"install", "--copy", "--no-desktop-shortcut", optedOutSource},
		{"install", "--copy", defaultSource},
	} {
		stdout.Reset()
		stderr.Reset()
		if code := Run(args, &stdout, &stderr, "test"); code != ExitSuccess {
			t.Fatalf("Run(%v) exit code = %d; stderr=%q", args, code, stderr.String())
		}
	}
	stdout.Reset()
	stderr.Reset()
	if code := Run([]string{"list", "--json"}, &stdout, &stderr, "test"); code != ExitSuccess {
		t.Fatalf("list exit code = %d; stderr=%q", code, stderr.String())
	}
	var items []manager.InventoryItem
	if err := json.Unmarshal(stdout.Bytes(), &items); err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("managed items = %d, want 2", len(items))
	}
	var optedOutShortcut, defaultShortcut string
	for _, item := range items {
		path := filepath.Join(home, "Desktop", item.Manifest.DesktopEntry)
		if item.Manifest.DesktopShortcut != nil && !*item.Manifest.DesktopShortcut {
			optedOutShortcut = path
		} else {
			defaultShortcut = path
		}
	}
	if optedOutShortcut == "" || defaultShortcut == "" {
		t.Fatalf("could not identify default and opted-out apps in %#v", items)
	}
	if _, err := os.Stat(optedOutShortcut); !os.IsNotExist(err) {
		t.Fatalf("per-app opted-out shortcut exists, stat error = %v", err)
	}
	if _, err := os.Stat(defaultShortcut); err != nil {
		t.Fatalf("default Desktop shortcut missing: %v", err)
	}

	for _, value := range []string{"false", "true"} {
		stdout.Reset()
		stderr.Reset()
		if code := Run([]string{"config", "set", "desktop.desktopShortcut", value}, &stdout, &stderr, "test"); code != ExitSuccess {
			t.Fatalf("config set %s exit code = %d; stderr=%q", value, code, stderr.String())
		}
		if value == "false" {
			if _, err := os.Stat(defaultShortcut); !os.IsNotExist(err) {
				t.Errorf("global disable left default shortcut, stat error = %v", err)
			}
		}
	}
	if _, err := os.Stat(defaultShortcut); err != nil {
		t.Errorf("global re-enable did not restore default shortcut: %v", err)
	}
	if _, err := os.Stat(optedOutShortcut); !os.IsNotExist(err) {
		t.Errorf("global re-enable ignored per-app opt-out, stat error = %v", err)
	}
}

func TestOpenHandlerCommandsOnlyRegisterPerUserTerminalHandler(t *testing.T) {
	home := t.TempDir()
	configHome := filepath.Join(home, "config")
	dataHome := filepath.Join(home, "data")
	stateHome := filepath.Join(home, "state")
	setEnvironment(t, map[string]string{
		"HOME":            home,
		"XDG_DATA_HOME":   dataHome,
		"XDG_CONFIG_HOME": configHome,
		"XDG_STATE_HOME":  stateHome,
	})
	var stdout, stderr bytes.Buffer
	if code := Run([]string{"open-handler", "enable"}, &stdout, &stderr, "test"); code != ExitSuccess {
		t.Fatalf("open-handler enable exit code = %d; stderr=%q", code, stderr.String())
	}
	handlerPath := filepath.Join(dataHome, "applications", "omai-appimage-open.desktop")
	handler, err := os.ReadFile(handlerPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(handler), "Terminal=true\n") ||
		!strings.Contains(string(handler), "open -- %f") {
		t.Errorf("handler is not terminal-backed with argument separator:\n%s", handler)
	}
	if _, err := os.Stat(filepath.Join(stateHome, "omai", "open-handler.json")); err != nil {
		t.Errorf("per-user restoration state missing: %v", err)
	}
	stdout.Reset()
	stderr.Reset()
	if code := Run([]string{"open-handler", "disable"}, &stdout, &stderr, "test"); code != ExitSuccess {
		t.Fatalf("open-handler disable exit code = %d; stderr=%q", code, stderr.String())
	}
	if _, err := os.Stat(handlerPath); !os.IsNotExist(err) {
		t.Errorf("disable left OMAI handler behind, stat error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(stateHome, "omai", "open-handler.json")); !os.IsNotExist(err) {
		t.Errorf("disable left OMAI state behind, stat error = %v", err)
	}
}

func TestOpenHandlerEnableFailureIsReported(t *testing.T) {
	home := t.TempDir()
	dataHome := filepath.Join(home, "data")
	configHome := filepath.Join(home, "config")
	stateHome := filepath.Join(home, "state")
	setEnvironment(t, map[string]string{
		"HOME":            home,
		"XDG_DATA_HOME":   dataHome,
		"XDG_CONFIG_HOME": configHome,
		"XDG_STATE_HOME":  stateHome,
	})
	applications := filepath.Join(dataHome, "applications")
	if err := os.MkdirAll(applications, 0o700); err != nil {
		t.Fatal(err)
	}
	handler := filepath.Join(applications, "omai-appimage-open.desktop")
	if err := os.WriteFile(handler, []byte("user-owned file"), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := Run([]string{"open-handler", "enable"}, &stdout, &stderr, "test"); code != ExitFailure {
		t.Fatalf("enable exit code = %d, want failure; stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stderr.String(), "unowned") {
		t.Errorf("enable error was not reported: %q", stderr.String())
	}
}

func TestFuzzyNameResolutionAndConfirmation(t *testing.T) {
	home := t.TempDir()
	setEnvironment(t, map[string]string{
		"HOME":            home,
		"XDG_DATA_HOME":   filepath.Join(home, "data"),
		"XDG_CONFIG_HOME": filepath.Join(home, "config"),
		"XDG_STATE_HOME":  filepath.Join(home, "state"),
	})
	source := makeCLIType1AppImageNamed(t, "Text Editor.AppImage", "")
	var stdout, stderr bytes.Buffer
	if code := Run([]string{"install", "--copy", "--no-desktop-shortcut", source}, &stdout, &stderr, "test"); code != ExitSuccess {
		t.Fatalf("install exit code = %d; stderr=%q", code, stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	if code := Run([]string{"list", "--json"}, &stdout, &stderr, "test"); code != ExitSuccess {
		t.Fatalf("list exit code = %d; stderr=%q", code, stderr.String())
	}
	var items []manager.InventoryItem
	if err := json.Unmarshal(stdout.Bytes(), &items); err != nil || len(items) != 1 {
		t.Fatalf("list = %#v, error = %v", items, err)
	}
	id := items[0].Manifest.ID

	stdout.Reset()
	stderr.Reset()
	if code := Run([]string{"info", "Text Editor"}, &stdout, &stderr, "test"); code != ExitSuccess ||
		!strings.Contains(stdout.String(), id) {
		t.Fatalf("exact display name lookup failed: code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	if code := Run([]string{"info", "Text Edtr"}, &stdout, &stderr, "test"); code != ExitFailure ||
		!strings.Contains(stderr.String(), "did you mean") {
		t.Fatalf("non-interactive typo code=%d, want failure with suggestion; stderr=%q", code, stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	if code := runCommand([]string{"info", "Text Edtr"}, strings.NewReader("yes\n"), &stdout, &stderr, true); code != ExitSuccess ||
		!strings.Contains(stdout.String(), id) {
		t.Fatalf("confirmed typo code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stderr.String(), "Did you mean") {
		t.Errorf("no confirmation prompt was shown: %q", stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	if code := runCommand([]string{"info", "Text Edtr"}, strings.NewReader("\n"), &stdout, &stderr, true); code != ExitSuccess {
		t.Fatalf("declined typo code=%d, want success with cancellation", code)
	}
	if strings.Contains(stdout.String(), "ID:") {
		t.Errorf("declined fuzzy match still printed app details: %q", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	if code := runCommand([]string{"update", "Text Edtr"}, strings.NewReader("yes\n"), &stdout, &stderr, true); code != ExitFailure {
		t.Fatalf("fuzzy update code=%d, want failure after confirmation; stdout=%q stderr=%q",
			code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stderr.String(), "Did you mean") {
		t.Errorf("update skipped fuzzy confirmation: %q", stderr.String())
	}
}

func TestAmbiguousNameResolutionListsCandidates(t *testing.T) {
	home := t.TempDir()
	setEnvironment(t, map[string]string{
		"HOME":            home,
		"XDG_DATA_HOME":   filepath.Join(home, "data"),
		"XDG_CONFIG_HOME": filepath.Join(home, "config"),
		"XDG_STATE_HOME":  filepath.Join(home, "state"),
	})
	for index, name := range []string{"Text Editor", "Text Editor Pro"} {
		updateInfo := fmt.Sprintf("zsync|https://updates.example/app-%d.zsync", index)
		source := makeCLIType1AppImageNamed(t, name+".AppImage", updateInfo)
		var stdout, stderr bytes.Buffer
		if code := Run([]string{"install", "--copy", "--no-desktop-shortcut", source}, &stdout, &stderr, "test"); code != ExitSuccess {
			t.Fatalf("install %q code = %d; stderr=%q", name, code, stderr.String())
		}
	}
	var stdout, stderr bytes.Buffer
	if code := Run([]string{"info", "Text Ed"}, &stdout, &stderr, "test"); code != ExitFailure {
		t.Fatalf("ambiguous lookup code = %d, want failure; stderr=%q", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "matches multiple apps") {
		t.Errorf("ambiguous error did not list candidates: %q", stderr.String())
	}
}

func TestReplacementRequiresConsentAndConfirmationDefaultsToNo(t *testing.T) {
	appManager, err := manager.New(t.TempDir(), "", config.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	copySource := true
	firstSource := makeCLIType1AppImage(t, "zsync|https://updates.example/first.zsync")
	first, err := appManager.Install(firstSource, manager.InstallOptions{
		ID: "org.example.Replace", Copy: &copySource,
	})
	if err != nil {
		t.Fatal(err)
	}
	oldPayload, err := os.ReadFile(first.PayloadPath)
	if err != nil {
		t.Fatal(err)
	}
	replacementSource := makeCLIType1AppImage(t, "zsync|https://updates.example/replacement.zsync")
	options := manager.InstallOptions{ID: first.Manifest.ID, Copy: &copySource}
	var output bytes.Buffer

	if _, cancelled, err := installWithConsent(replacementSource, options, appManager,
		strings.NewReader(""), &output, false); !errors.Is(err, manager.ErrReplacementRequired) || cancelled {
		t.Fatalf("non-interactive replacement = (cancelled %t, error %v), want consent error", cancelled, err)
	}
	if _, cancelled, err := installWithConsent(replacementSource, options, appManager,
		strings.NewReader("\n"), &output, true); err != nil || !cancelled {
		t.Fatalf("default-no replacement = (cancelled %t, error %v), want cancel", cancelled, err)
	}
	current, err := os.ReadFile(first.PayloadPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(current, oldPayload) {
		t.Fatal("declining replacement changed the old payload")
	}

	result, cancelled, err := installWithConsent(replacementSource, options, appManager,
		strings.NewReader("yes\n"), &output, true)
	if err != nil || cancelled {
		t.Fatalf("confirmed replacement = (cancelled %t, error %v)", cancelled, err)
	}
	current, err = os.ReadFile(first.PayloadPath)
	if err != nil {
		t.Fatal(err)
	}
	replacement, err := os.ReadFile(replacementSource)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(current, replacement) || result.Manifest.ID != first.Manifest.ID {
		t.Fatal("confirmed replacement did not atomically install the new image under the same ID")
	}
}

func makeCLIType1AppImage(t *testing.T, updateInformation string) string {
	t.Helper()
	return makeCLIType1AppImageNamed(t, "CLI Editor.AppImage", updateInformation)
}

func makeCLIType1AppImageNamed(t *testing.T, name, updateInformation string) string {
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
	if updateInformation != "" {
		copy(descriptor[883:], append([]byte(updateInformation), 0))
	}
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

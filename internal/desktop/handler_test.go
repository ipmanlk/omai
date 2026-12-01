package desktop

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOpenHandlerEnableAndDisableRestoreOnlyUnchangedDefaults(t *testing.T) {
	root := t.TempDir()
	dataHome := filepath.Join(root, "data")
	configHome := filepath.Join(root, "config")
	stateHome := filepath.Join(root, "state")
	for _, directory := range []string{dataHome, configHome, stateHome} {
		if err := os.MkdirAll(directory, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	mimePath := filepath.Join(configHome, "mimeapps.list")
	original := "[Added Associations]\ntext/plain=editor.desktop;\n\n[Default Applications]\n" +
		"application/x-iso9660-appimage=old-iso.desktop;fallback.desktop;\n" +
		"application/x-appimage=old-app.desktop;\n"
	if err := os.WriteFile(mimePath, []byte(original), 0o640); err != nil {
		t.Fatal(err)
	}

	result, err := EnableOpenHandler(dataHome, configHome, stateHome, "/home/user/bin/omai")
	if err != nil {
		t.Fatalf("EnableOpenHandler() error = %v", err)
	}
	if len(result.MIMETypes) != 3 {
		t.Errorf("enabled MIME types = %v, want all supported types", result.MIMETypes)
	}
	mimeData, err := os.ReadFile(mimePath)
	if err != nil {
		t.Fatal(err)
	}
	for _, mime := range appImageMIMETypes() {
		if !strings.Contains(string(mimeData), mime+"="+openHandlerDesktopName+";") {
			t.Errorf("MIME default for %q not set:\n%s", mime, mimeData)
		}
	}
	if !strings.Contains(string(mimeData), "text/plain=editor.desktop;") {
		t.Errorf("unrelated MIME default changed:\n%s", mimeData)
	}
	if info, err := os.Stat(filepath.Join(dataHome, "applications", openHandlerDesktopName)); err != nil || info.Mode().Perm() != 0o644 {
		t.Errorf("handler file info = %v, error = %v; want mode 0644", info, err)
	}
	if info, err := os.Stat(filepath.Join(stateHome, "omai", "open-handler.json")); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("state file info = %v, error = %v; want mode 0600", info, err)
	}

	// A later user choice is not overwritten by another enable or disable.
	changed := strings.Replace(string(mimeData),
		"application/x-appimage="+openHandlerDesktopName+";",
		"application/x-appimage=other.desktop;", 1)
	if err := os.WriteFile(mimePath, []byte(changed), 0o640); err != nil {
		t.Fatal(err)
	}
	if _, err := EnableOpenHandler(dataHome, configHome, stateHome, "/home/user/bin/omai"); err != nil {
		t.Fatalf("repeated EnableOpenHandler() error = %v", err)
	}
	afterRepeatedEnable, err := os.ReadFile(mimePath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(afterRepeatedEnable), "application/x-appimage=other.desktop;") {
		t.Errorf("repeated enable overwrote a user's changed default:\n%s", afterRepeatedEnable)
	}
	if _, err := DisableOpenHandler(dataHome, configHome, stateHome); err != nil {
		t.Fatalf("DisableOpenHandler() error = %v", err)
	}
	afterDisable, err := os.ReadFile(mimePath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(afterDisable), "application/x-iso9660-appimage=old-iso.desktop;fallback.desktop;") {
		t.Errorf("disable did not restore original default:\n%s", afterDisable)
	}
	if !strings.Contains(string(afterDisable), "application/x-appimage=other.desktop;") {
		t.Errorf("disable overwrote changed default:\n%s", afterDisable)
	}
	if _, err := os.Stat(filepath.Join(dataHome, "applications", openHandlerDesktopName)); !os.IsNotExist(err) {
		t.Errorf("handler file remains after disable, stat error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(stateHome, "omai", "open-handler.json")); !os.IsNotExist(err) {
		t.Errorf("state file remains after disable, stat error = %v", err)
	}
}

func TestOpenHandlerDoesNotRestoreItselfAsDefault(t *testing.T) {
	root := t.TempDir()
	dataHome := filepath.Join(root, "data")
	configHome := filepath.Join(root, "config")
	stateHome := filepath.Join(root, "state")
	for _, directory := range []string{dataHome, configHome, stateHome} {
		if err := os.MkdirAll(directory, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	mimePath := filepath.Join(configHome, "mimeapps.list")
	original := "[Default Applications]\napplication/x-appimage=" + openHandlerDesktopName + ";\n"
	if err := os.WriteFile(mimePath, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := EnableOpenHandler(dataHome, configHome, stateHome, "/bin/omai"); err != nil {
		t.Fatalf("EnableOpenHandler() error = %v", err)
	}
	if _, err := DisableOpenHandler(dataHome, configHome, stateHome); err != nil {
		t.Fatalf("DisableOpenHandler() error = %v", err)
	}
	data, err := os.ReadFile(mimePath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), openHandlerDesktopName) {
		t.Errorf("disable restored OMAI itself as the default:\n%s", data)
	}
	if strings.Contains(string(data), "application/x-appimage=") {
		t.Errorf("disable left a dangling default entry:\n%s", data)
	}
}

func TestOpenHandlerPreservesFallbacksAndWhitespaceKeys(t *testing.T) {
	root := t.TempDir()
	dataHome := filepath.Join(root, "data")
	configHome := filepath.Join(root, "config")
	stateHome := filepath.Join(root, "state")
	for _, directory := range []string{dataHome, configHome, stateHome} {
		if err := os.MkdirAll(directory, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	mimePath := filepath.Join(configHome, "mimeapps.list")
	original := "[Default Applications]\napplication/x-appimage = other.desktop;fallback.desktop;\n"
	if err := os.WriteFile(mimePath, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := EnableOpenHandler(dataHome, configHome, stateHome, "/bin/omai"); err != nil {
		t.Fatalf("EnableOpenHandler() error = %v", err)
	}
	enabled, err := os.ReadFile(mimePath)
	if err != nil {
		t.Fatal(err)
	}
	wantEnabled := "application/x-appimage=" + openHandlerDesktopName + ";other.desktop;fallback.desktop;"
	if !strings.Contains(string(enabled), wantEnabled) {
		t.Errorf("enable did not preserve fallbacks:\n%s", enabled)
	}
	if strings.Count(string(enabled), "application/x-appimage") != 1 {
		t.Errorf("enable left duplicate MIME keys:\n%s", enabled)
	}
	if _, err := DisableOpenHandler(dataHome, configHome, stateHome); err != nil {
		t.Fatalf("DisableOpenHandler() error = %v", err)
	}
	disabled, err := os.ReadFile(mimePath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(disabled), "application/x-appimage=other.desktop;fallback.desktop;") {
		t.Errorf("disable did not restore the original default:\n%s", disabled)
	}
	if strings.Count(string(disabled), "application/x-appimage") != 1 {
		t.Errorf("disable left duplicate MIME keys:\n%s", disabled)
	}
}

func TestRepeatedEnablePreservesChangedPrimaryWithOMAIFallback(t *testing.T) {
	root := t.TempDir()
	dataHome := filepath.Join(root, "data")
	configHome := filepath.Join(root, "config")
	stateHome := filepath.Join(root, "state")
	for _, directory := range []string{dataHome, configHome, stateHome} {
		if err := os.MkdirAll(directory, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	mimePath := filepath.Join(configHome, "mimeapps.list")
	if err := os.WriteFile(mimePath, []byte("[Default Applications]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := EnableOpenHandler(dataHome, configHome, stateHome, "/bin/omai"); err != nil {
		t.Fatal(err)
	}
	changed := "[Default Applications]\napplication/x-appimage=other.desktop;" + openHandlerDesktopName + ";\n"
	if err := os.WriteFile(mimePath, []byte(changed), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := EnableOpenHandler(dataHome, configHome, stateHome, "/bin/omai"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(mimePath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "application/x-appimage=other.desktop;"+openHandlerDesktopName+";") {
		t.Errorf("repeated enable overrode the user's primary handler:\n%s", data)
	}
}

func TestOpenHandlerRefusesUnownedEntry(t *testing.T) {
	root := t.TempDir()
	dataHome := filepath.Join(root, "data")
	configHome := filepath.Join(root, "config")
	stateHome := filepath.Join(root, "state")
	if err := os.MkdirAll(filepath.Join(dataHome, "applications"), 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dataHome, "applications", openHandlerDesktopName)
	if err := os.WriteFile(path, []byte("user file"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := EnableOpenHandler(dataHome, configHome, stateHome, "/bin/omai"); err == nil {
		t.Fatal("EnableOpenHandler() error = nil, want unowned-file refusal")
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("unowned file was removed: %v", err)
	}
}

func TestDisableOpenHandlerRefusesInvalidState(t *testing.T) {
	root := t.TempDir()
	stateHome := filepath.Join(root, "state")
	statePath := filepath.Join(stateHome, "omai", "open-handler.json")
	if err := os.MkdirAll(filepath.Dir(statePath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(statePath, []byte("{invalid"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := DisableOpenHandler(filepath.Join(root, "data"), filepath.Join(root, "config"), stateHome); err == nil {
		t.Fatal("DisableOpenHandler() error = nil, want invalid-state refusal")
	}
}

func TestOpenHandlerRefusesUnsafePreviousDefaultBeforeChangingFiles(t *testing.T) {
	root := t.TempDir()
	dataHome := filepath.Join(root, "data")
	configHome := filepath.Join(root, "config")
	stateHome := filepath.Join(root, "state")
	if err := os.MkdirAll(configHome, 0o700); err != nil {
		t.Fatal(err)
	}
	mimePath := filepath.Join(configHome, "mimeapps.list")
	original := "[Default Applications]\napplication/x-appimage=../outside.desktop;\n"
	if err := os.WriteFile(mimePath, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := EnableOpenHandler(dataHome, configHome, stateHome, "/bin/omai"); err == nil {
		t.Fatal("EnableOpenHandler() error = nil, want unsafe previous-default rejection")
	}
	if _, err := os.Stat(filepath.Join(dataHome, "applications", openHandlerDesktopName)); !os.IsNotExist(err) {
		t.Errorf("handler was written despite invalid prior default, stat error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(stateHome, "omai", "open-handler.json")); !os.IsNotExist(err) {
		t.Errorf("state was written despite invalid prior default, stat error = %v", err)
	}
	current, err := os.ReadFile(mimePath)
	if err != nil {
		t.Fatal(err)
	}
	if string(current) != original {
		t.Errorf("invalid prior default was modified:\n%s", current)
	}
}

func TestDisableOpenHandlerKeepsHandlerWhenStateBecomesInvalid(t *testing.T) {
	root := t.TempDir()
	dataHome := filepath.Join(root, "data")
	configHome := filepath.Join(root, "config")
	stateHome := filepath.Join(root, "state")
	for _, directory := range []string{dataHome, configHome, stateHome} {
		if err := os.MkdirAll(directory, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := EnableOpenHandler(dataHome, configHome, stateHome, "/bin/omai"); err != nil {
		t.Fatal(err)
	}
	handlerPath := filepath.Join(dataHome, "applications", openHandlerDesktopName)
	statePath := filepath.Join(stateHome, "omai", "open-handler.json")
	if err := os.WriteFile(statePath, []byte(`{"schemaVersion":1,"previousDefaults":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := DisableOpenHandler(dataHome, configHome, stateHome); err == nil {
		t.Fatal("DisableOpenHandler() error = nil, want invalid-state rejection")
	}
	if _, err := os.Stat(handlerPath); err != nil {
		t.Errorf("handler was removed despite invalid state: %v", err)
	}
	mimeData, err := os.ReadFile(filepath.Join(configHome, "mimeapps.list"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(mimeData), "application/x-appimage="+openHandlerDesktopName+";") {
		t.Errorf("MIME default changed despite invalid state:\n%s", mimeData)
	}
}

func TestMIMEDefaultsEditorPreservesOtherSections(t *testing.T) {
	input := []byte("[Added Associations]\napplication/x-appimage=viewer.desktop;\n\n[Default Applications]\n" +
		"application/x-appimage=old.desktop;\ntext/plain=editor.desktop;\n\n[Other]\nkey=value\n")
	value := openHandlerDesktopName + ";"
	output := string(editMimeDefaults(input, map[string]*string{
		"application/x-appimage":   &value,
		"application/vnd.appimage": nil,
	}))
	if !strings.Contains(output, "application/x-appimage="+openHandlerDesktopName+";") ||
		!strings.Contains(output, "text/plain=editor.desktop;") ||
		!strings.Contains(output, "[Other]\nkey=value") ||
		!strings.Contains(output, "[Added Associations]\napplication/x-appimage=viewer.desktop;") {
		t.Errorf("edited mimeapps.list did not preserve unrelated content:\n%s", output)
	}
}

func TestReadHandlerStateRejectsUnsafePermissionsAndDefaults(t *testing.T) {
	root := t.TempDir()
	statePath := filepath.Join(root, "open-handler.json")
	valid := `{"schemaVersion":1,"previousDefaults":{"application/x-iso9660-appimage":"","application/x-appimage":"","application/vnd.appimage":""}}`
	for _, test := range []struct {
		name string
		data string
		mode os.FileMode
	}{
		{
			name: "newline injection",
			data: `{"schemaVersion":1,"previousDefaults":{"application/x-iso9660-appimage":"x.desktop;\n[Default Applications]","application/x-appimage":"","application/vnd.appimage":""}}`,
			mode: 0o600,
		},
		{
			name: "trailing malformed data",
			data: valid + " trailing",
			mode: 0o600,
		},
		{
			name: "publicly readable state",
			data: valid,
			mode: 0o644,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := os.WriteFile(statePath, []byte(test.data), test.mode); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(statePath, test.mode); err != nil {
				t.Fatal(err)
			}
			if _, exists, err := readHandlerState(statePath); err == nil || exists {
				t.Fatalf("readHandlerState() = (_, %t, %v), want invalid state error", exists, err)
			}
		})
	}
}

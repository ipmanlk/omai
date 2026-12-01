package desktop

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIntegratorStagesAndCommitsMenuShortcutAndIcon(t *testing.T) {
	dataHome := t.TempDir()
	desktopDir := filepath.Join(t.TempDir(), "Desktop")
	if err := os.Mkdir(desktopDir, 0o700); err != nil {
		t.Fatal(err)
	}
	integrator, err := NewIntegrator(dataHome, desktopDir)
	if err != nil {
		t.Fatal(err)
	}
	app := testDesktopApp(t, dataHome, desktopIcon(t, color.RGBA{R: 20, G: 80, B: 160, A: 255}))
	plan, err := integrator.Prepare(app, Options{
		MenuEntry:       true,
		DesktopShortcut: true,
		RespectOptOut:   true,
	})
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	if plan.IconName != "omai-org.example.Editor" || plan.IconSHA256 == "" {
		t.Errorf("icon output = (%q, %q), want OMAI icon and digest", plan.IconName, plan.IconSHA256)
	}
	staged, err := integrator.Stage(plan)
	if err != nil {
		t.Fatalf("Stage() error = %v", err)
	}
	defer staged.Cleanup()
	warnings, err := integrator.Commit(staged)
	if err != nil {
		t.Fatalf("Commit() error = %v", err)
	}
	if len(warnings) != 0 {
		t.Errorf("Commit() warnings = %v, want none", warnings)
	}

	menuPath := filepath.Join(dataHome, "applications", "omai-org.example.Editor.desktop")
	shortcutPath := filepath.Join(desktopDir, filepath.Base(menuPath))
	iconPath := filepath.Join(dataHome, "icons", "hicolor", "128x128", "apps", "omai-org.example.Editor.png")
	for _, path := range []string{menuPath, shortcutPath, iconPath} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("expected integration output %q: %v", path, err)
		}
	}
	assertDesktopMode(t, menuPath, 0o644)
	assertDesktopMode(t, shortcutPath, 0o755)
	assertDesktopMode(t, iconPath, 0o644)
	menu, err := os.ReadFile(menuPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(menu), "X-OMAI-AppID=org.example.Editor\n") {
		t.Errorf("menu entry lacks ownership ID:\n%s", menu)
	}
	if !strings.Contains(string(menu), "Exec=\""+app.Entry.CommandPath+"\"\n") {
		t.Errorf("menu entry does not point directly to the managed AppImage:\n%s", menu)
	}
}

func TestIntegratorUpdatesAndRemovesOnlyOwnedOutputs(t *testing.T) {
	dataHome := t.TempDir()
	desktopDir := t.TempDir()
	integrator, err := NewIntegrator(dataHome, desktopDir)
	if err != nil {
		t.Fatal(err)
	}
	app := testDesktopApp(t, dataHome, desktopIcon(t, color.RGBA{R: 255, A: 255}))
	first, err := integrator.Prepare(app, Options{MenuEntry: true, DesktopShortcut: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := commitPlan(t, integrator, first); err != nil {
		t.Fatal(err)
	}

	app.PreviousIconSHA256 = first.IconSHA256
	app.IconData = desktopIcon(t, color.RGBA{B: 255, A: 255})
	second, err := integrator.Prepare(app, Options{MenuEntry: true, DesktopShortcut: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := commitPlan(t, integrator, second); err != nil {
		t.Fatalf("replace owned integration output: %v", err)
	}
	if second.IconSHA256 == first.IconSHA256 {
		t.Fatal("test icons unexpectedly have the same digest")
	}

	app.PreviousIconSHA256 = second.IconSHA256
	disabled, err := integrator.Prepare(app, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := commitPlan(t, integrator, disabled); err != nil {
		t.Fatalf("remove owned integration output: %v", err)
	}
	for _, path := range []string{
		filepath.Join(dataHome, "applications", "omai-org.example.Editor.desktop"),
		filepath.Join(desktopDir, "omai-org.example.Editor.desktop"),
		filepath.Join(dataHome, "icons", "hicolor", "128x128", "apps", "omai-org.example.Editor.png"),
	} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Errorf("owned output %q remains, stat error = %v", path, err)
		}
	}
}

func TestIntegratorRefusesUnownedFilesAndHonorsPublisherOptOut(t *testing.T) {
	dataHome := t.TempDir()
	desktopDir := t.TempDir()
	integrator, err := NewIntegrator(dataHome, desktopDir)
	if err != nil {
		t.Fatal(err)
	}
	menuDir := filepath.Join(dataHome, "applications")
	if err := os.MkdirAll(menuDir, 0o755); err != nil {
		t.Fatal(err)
	}
	menuPath := filepath.Join(menuDir, "omai-org.example.Editor.desktop")
	if err := os.WriteFile(menuPath, []byte("user-owned launcher"), 0o644); err != nil {
		t.Fatal(err)
	}
	plan, err := integrator.Prepare(testDesktopApp(t, dataHome, nil), Options{MenuEntry: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := integrator.Stage(plan); err == nil {
		t.Fatal("Stage() error = nil, want unowned file collision")
	}
	if got, err := os.ReadFile(menuPath); err != nil || string(got) != "user-owned launcher" {
		t.Errorf("unowned launcher changed to %q (error %v)", got, err)
	}

	optOutApp := testDesktopApp(t, dataHome, nil)
	optOutApp.PublisherOptOut = true
	optOut, err := integrator.Prepare(optOutApp, Options{
		MenuEntry:       true,
		DesktopShortcut: true,
		RespectOptOut:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !optOut.IntegrationOptOut || len(optOut.Warnings) == 0 {
		t.Errorf("opt-out plan = %#v, want blocked plan and warning", optOut)
	}
}

func TestIntegratorSkipsUnavailableDesktopFolder(t *testing.T) {
	dataHome := t.TempDir()
	missingDesktop := filepath.Join(t.TempDir(), "missing")
	integrator, err := NewIntegrator(dataHome, missingDesktop)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := integrator.Prepare(testDesktopApp(t, dataHome, nil), Options{
		MenuEntry:       true,
		DesktopShortcut: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Warnings) == 0 {
		t.Fatal("Prepare() warnings = none, want unavailable Desktop-folder warning")
	}
	for _, change := range plan.Changes {
		if change.Path == filepath.Join(missingDesktop, "omai-org.example.Editor.desktop") {
			t.Fatal("plan includes a shortcut in an unavailable Desktop folder")
		}
	}
}

func TestIntegratorRejectsSymlinkedApplicationsDirectory(t *testing.T) {
	realOutside := t.TempDir()
	symlinkData := t.TempDir()
	if err := os.Symlink(realOutside, filepath.Join(symlinkData, "applications")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	escaped, err := NewIntegrator(symlinkData, "")
	if err != nil {
		t.Fatal(err)
	}
	escapedPlan, err := escaped.Prepare(testDesktopApp(t, symlinkData, nil), Options{MenuEntry: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := escaped.Stage(escapedPlan); err == nil {
		t.Fatal("Stage() error = nil, want symlink containment error")
	}
}

func testDesktopApp(t *testing.T, dataHome string, icon []byte) App {
	t.Helper()
	return App{
		Entry: Entry{
			ID:           "org.example.Editor",
			DisplayName:  "Editor",
			Comment:      "A safe editor",
			Categories:   []string{"Utility"},
			CommandPath:  filepath.Join(dataHome, "appimages", "editor"),
			AppImageName: "org.example.Editor",
			Version:      "1.0",
			Architecture: "amd64",
			IconName:     "editor",
		},
		IconData: icon,
	}
}

func desktopIcon(t *testing.T, fill color.RGBA) []byte {
	t.Helper()
	var output bytes.Buffer
	icon := image.NewRGBA(image.Rect(0, 0, 2, 2))
	for y := 0; y < 2; y++ {
		for x := 0; x < 2; x++ {
			icon.SetRGBA(x, y, fill)
		}
	}
	if err := png.Encode(&output, icon); err != nil {
		t.Fatal(err)
	}
	return output.Bytes()
}

func commitPlan(t *testing.T, integrator *Integrator, plan Plan) error {
	t.Helper()
	staged, err := integrator.Stage(plan)
	if err != nil {
		return err
	}
	defer staged.Cleanup()
	_, err = integrator.Commit(staged)
	return err
}

func assertDesktopMode(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != mode {
		t.Errorf("mode for %q = %#o, want %#o", path, got, mode)
	}
}

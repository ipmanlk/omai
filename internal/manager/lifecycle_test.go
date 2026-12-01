package manager

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"omai/internal/config"
)

func TestRemoveLeavesModifiedPayloadAndRemovesRegistration(t *testing.T) {
	source := makeManagerAppImage(t, "Modified.AppImage", "org.example.Modified", "1.0")
	dataHome := t.TempDir()
	manager, err := New(dataHome, "", config.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	copySource := true
	installed, err := manager.Install(source, InstallOptions{Copy: &copySource})
	if err != nil {
		t.Fatal(err)
	}

	payload, err := os.OpenFile(installed.PayloadPath, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := payload.Write([]byte("user modification")); err != nil {
		_ = payload.Close()
		t.Fatal(err)
	}
	if err := payload.Close(); err != nil {
		t.Fatal(err)
	}

	result, err := manager.Remove(installed.Manifest.ID)
	if err != nil {
		t.Fatalf("Remove() error = %v", err)
	}
	if !result.PayloadLeftBehind {
		t.Fatal("Remove() PayloadLeftBehind = false, want true")
	}
	if len(result.Warnings) == 0 {
		t.Fatal("Remove() returned no warning for modified payload")
	}
	if _, err := os.Stat(installed.PayloadPath); err != nil {
		t.Fatalf("modified payload was deleted: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dataHome, "appimages", ".metadata", installed.Manifest.ID+".json")); !os.IsNotExist(err) {
		t.Errorf("manifest still exists after remove, stat error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(dataHome, "applications", installed.Manifest.DesktopEntry)); !os.IsNotExist(err) {
		t.Errorf("OMAI menu entry still exists after remove, stat error = %v", err)
	}
}

func TestRemoveDeletesIntactManagedPayload(t *testing.T) {
	source := makeManagerAppImage(t, "Intact.AppImage", "org.example.Intact", "1.0")
	manager, err := New(t.TempDir(), "", config.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	copySource := true
	installed, err := manager.Install(source, InstallOptions{Copy: &copySource})
	if err != nil {
		t.Fatal(err)
	}
	result, err := manager.Remove(installed.Manifest.ID)
	if err != nil {
		t.Fatal(err)
	}
	if result.PayloadLeftBehind {
		t.Fatal("Remove() PayloadLeftBehind = true, want false")
	}
	if _, err := os.Stat(installed.PayloadPath); !os.IsNotExist(err) {
		t.Errorf("payload still exists after removal, stat error = %v", err)
	}
}

func TestRelinkMatchingAnotherInstalledAppKeepsRequestedApp(t *testing.T) {
	firstSource := makeManagerAppImage(t, "Relink A.AppImage", "org.example.RelinkA", "1.0")
	secondSource := makeManagerAppImage(t, "Relink B.AppImage", "org.example.RelinkB", "1.0")
	manager, err := New(t.TempDir(), "", config.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	copySource := true
	first, err := manager.Install(firstSource, InstallOptions{
		ID: "org.example.RelinkA", CommandName: "relink-a", Copy: &copySource,
	})
	if err != nil {
		t.Fatal(err)
	}
	second, err := manager.Install(secondSource, InstallOptions{
		ID: "org.example.RelinkB", CommandName: "relink-b", Copy: &copySource,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(first.PayloadPath, []byte("corrupted"), 0o700); err != nil {
		t.Fatal(err)
	}

	result, err := manager.Relink(first.Manifest.ID, secondSource, &copySource)
	if err != nil {
		t.Fatalf("Relink() error = %v", err)
	}
	if result.Manifest.ID != first.Manifest.ID || result.Duplicate {
		t.Fatalf("Relink() = %#v, want the requested app and no duplicate shortcut", result)
	}
	firstBytes, err := os.ReadFile(first.PayloadPath)
	if err != nil {
		t.Fatal(err)
	}
	secondBytes, err := os.ReadFile(second.PayloadPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(firstBytes, secondBytes) {
		t.Error("relinked payload does not contain the supplied image")
	}
	if _, err := os.Stat(secondSource); err != nil {
		t.Errorf("relink --copy removed the supplied source: %v", err)
	}
	items, err := manager.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Errorf("inventory has %d apps after relink, want 2", len(items))
	}
}

func TestRelinkMoveModeKeepsAnotherAppsManagedPayload(t *testing.T) {
	firstSource := makeManagerAppImage(t, "Relink Move A.AppImage", "org.example.RelinkMoveA", "1.0")
	secondSource := makeManagerAppImage(t, "Relink Move B.AppImage", "org.example.RelinkMoveB", "1.0")
	manager, err := New(t.TempDir(), "", config.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	copySource := true
	first, err := manager.Install(firstSource, InstallOptions{
		ID: "org.example.RelinkMoveA", CommandName: "relink-move-a", Copy: &copySource,
	})
	if err != nil {
		t.Fatal(err)
	}
	second, err := manager.Install(secondSource, InstallOptions{
		ID: "org.example.RelinkMoveB", CommandName: "relink-move-b", Copy: &copySource,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(first.PayloadPath, []byte("corrupted"), 0o700); err != nil {
		t.Fatal(err)
	}

	moveSource := false
	result, err := manager.Relink(first.Manifest.ID, second.PayloadPath, &moveSource)
	if err != nil {
		t.Fatalf("Relink(move) error = %v", err)
	}
	if _, err := os.Stat(second.PayloadPath); err != nil {
		t.Fatalf("relink deleted the other app's managed payload: %v", err)
	}
	if len(result.Warnings) == 0 {
		t.Error("relink did not warn that the source belongs to another app")
	}
	firstBytes, err := os.ReadFile(first.PayloadPath)
	if err != nil {
		t.Fatal(err)
	}
	secondBytes, err := os.ReadFile(second.PayloadPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(firstBytes, secondBytes) {
		t.Error("relinked payload does not contain the supplied image")
	}

	duplicate, err := manager.Install(second.PayloadPath, InstallOptions{})
	if err != nil {
		t.Fatalf("Install(duplicate of another app's payload) error = %v", err)
	}
	if !duplicate.Duplicate || duplicate.Manifest.ID != first.Manifest.ID {
		t.Fatalf("Install(duplicate) = %#v, want duplicate of %q", duplicate, first.Manifest.ID)
	}
	if _, err := os.Stat(second.PayloadPath); err != nil {
		t.Fatalf("duplicate import deleted the other app's managed payload: %v", err)
	}
	if len(duplicate.Warnings) == 0 {
		t.Error("duplicate import did not warn that the source belongs to another app")
	}
}

func TestRepairRenameAndRelinkPreserveStableIdentity(t *testing.T) {
	source := makeManagerAppImage(t, "Lifecycle Editor.AppImage", "org.example.Lifecycle", "1.0")
	dataHome := t.TempDir()
	desktopDir := filepath.Join(t.TempDir(), "Desktop")
	if err := os.Mkdir(desktopDir, 0o700); err != nil {
		t.Fatal(err)
	}
	manager, err := New(dataHome, desktopDir, config.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	copySource := true
	installed, err := manager.Install(source, InstallOptions{Copy: &copySource})
	if err != nil {
		t.Fatal(err)
	}
	originalID := installed.Manifest.ID
	originalInstalledAt := installed.Manifest.InstalledAt
	menuPath := filepath.Join(dataHome, "applications", installed.Manifest.DesktopEntry)
	if err := os.Remove(menuPath); err != nil {
		t.Fatal(err)
	}
	repaired, err := manager.Repair(originalID)
	if err != nil {
		t.Fatal(err)
	}
	if len(repaired) != 1 || !repaired[0].Repaired {
		t.Fatalf("Repair() = %#v, want one repaired app", repaired)
	}
	if _, err := os.Stat(menuPath); err != nil {
		t.Fatalf("repair did not recreate missing menu launcher: %v", err)
	}

	renamed, err := manager.Rename(originalID, "lifecycle-editor")
	if err != nil {
		t.Fatalf("Rename() error = %v", err)
	}
	if renamed.Manifest.ID != originalID || renamed.Manifest.CommandName != "lifecycle-editor" ||
		!renamed.Manifest.InstalledAt.Equal(originalInstalledAt) {
		t.Errorf("Rename() manifest = %#v, want same identity and timestamp", renamed.Manifest)
	}
	if _, err := os.Stat(renamed.OldPayloadPath); !os.IsNotExist(err) {
		t.Errorf("old command payload remains after rename, stat error = %v", err)
	}
	if _, err := os.Stat(renamed.NewPayloadPath); err != nil {
		t.Fatalf("renamed payload missing: %v", err)
	}
	entryData, err := os.ReadFile(menuPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(entryData), renamed.NewPayloadPath) {
		t.Errorf("renamed menu entry does not invoke the new path:\n%s", entryData)
	}

	if err := os.Remove(renamed.NewPayloadPath); err != nil {
		t.Fatal(err)
	}
	relinked, err := manager.Relink(originalID, source, &copySource)
	if err != nil {
		t.Fatalf("Relink() error = %v", err)
	}
	if relinked.Manifest.ID != originalID || relinked.Manifest.CommandName != "lifecycle-editor" ||
		relinked.Manifest.IdentitySource != installed.Manifest.IdentitySource ||
		!relinked.Manifest.InstalledAt.Equal(originalInstalledAt) {
		t.Errorf("Relink() manifest = %#v, want previous identity, command, and timestamp", relinked.Manifest)
	}
	if _, err := os.Stat(source); err != nil {
		t.Errorf("relink --copy removed its source: %v", err)
	}
}

func TestRepairHonorsPerAppShortcutOptOutWhenGlobalSettingIsRestored(t *testing.T) {
	dataHome := t.TempDir()
	desktopDir := filepath.Join(t.TempDir(), "Desktop")
	if err := os.Mkdir(desktopDir, 0o700); err != nil {
		t.Fatal(err)
	}
	manager, err := New(dataHome, desktopDir, config.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	copySource := true
	optOut := false
	optedOutSource := makeManagerAppImage(t, "Opted Out.AppImage", "org.example.OptedOut", "1.0")
	optedOut, err := manager.Install(optedOutSource, InstallOptions{
		Copy: &copySource, CommandName: "opted-out-app", DesktopShortcut: &optOut,
	})
	if err != nil {
		t.Fatal(err)
	}
	defaultSource := makeManagerAppImage(t, "Default Shortcut.AppImage", "org.example.DefaultShortcut", "1.0")
	defaultApp, err := manager.Install(defaultSource, InstallOptions{Copy: &copySource, CommandName: "default-shortcut"})
	if err != nil {
		t.Fatal(err)
	}
	optedOutShortcut := filepath.Join(desktopDir, optedOut.Manifest.DesktopEntry)
	defaultShortcut := filepath.Join(desktopDir, defaultApp.Manifest.DesktopEntry)
	if _, err := os.Stat(optedOutShortcut); !os.IsNotExist(err) {
		t.Fatalf("per-app opt-out created a Desktop shortcut, stat error = %v", err)
	}
	if _, err := os.Stat(defaultShortcut); err != nil {
		t.Fatalf("default Desktop shortcut missing: %v", err)
	}

	manager.config.Desktop.DesktopShortcut = false
	if results, err := manager.Repair(""); err != nil || len(results) != 2 {
		t.Fatalf("Repair(global disable) = %#v, error = %v", results, err)
	}
	if _, err := os.Stat(defaultShortcut); !os.IsNotExist(err) {
		t.Errorf("global disable left Desktop shortcut, stat error = %v", err)
	}
	manager.config.Desktop.DesktopShortcut = true
	if results, err := manager.Repair(""); err != nil || len(results) != 2 {
		t.Fatalf("Repair(global re-enable) = %#v, error = %v", results, err)
	}
	if _, err := os.Stat(defaultShortcut); err != nil {
		t.Errorf("global re-enable did not restore default shortcut: %v", err)
	}
	if _, err := os.Stat(optedOutShortcut); !os.IsNotExist(err) {
		t.Errorf("global re-enable ignored per-app opt-out, stat error = %v", err)
	}
}

package manager

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-filesystems/squashfs"

	"omai/internal/appimage"
	"omai/internal/config"
	"omai/internal/desktop"
	"omai/internal/manifest"
)

func TestInstallChecksFreeSpaceBeforeStaging(t *testing.T) {
	source := makeManagerAppImage(t, "Insufficient Space.AppImage", "org.example.InsufficientSpace", "1.0")
	manager, err := New(t.TempDir(), "", config.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	wantErr := errors.New("simulated insufficient space")
	var checkedPath string
	var checkedSize int64
	manager.checkSpace = func(path string, size int64) error {
		checkedPath = path
		checkedSize = size
		return wantErr
	}
	if _, err := manager.Install(source, InstallOptions{}); !errors.Is(err, wantErr) {
		t.Fatalf("Install() error = %v, want insufficient-space error", err)
	}
	info, err := os.Stat(source)
	if err != nil {
		t.Fatalf("failed install removed its source: %v", err)
	}
	if checkedPath != manager.StoreRoot() || checkedSize != info.Size() {
		t.Errorf("space check used (%q, %d), want (%q, %d)", checkedPath, checkedSize, manager.StoreRoot(), info.Size())
	}
	items, err := manager.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 0 {
		t.Errorf("failed import left managed inventory: %#v", items)
	}
}

func TestInstallMovesValidatedAppImageAndCreatesManifestAndLaunchers(t *testing.T) {
	imagePath := makeManagerAppImage(t, "Editor.AppImage", "org.example.Editor", "1.0.0")
	dataHome := t.TempDir()
	desktopDir := filepath.Join(t.TempDir(), "Desktop")
	if err := os.Mkdir(desktopDir, 0o700); err != nil {
		t.Fatal(err)
	}
	manager, err := New(dataHome, desktopDir, config.Defaults())
	if err != nil {
		t.Fatal(err)
	}

	result, err := manager.Install(imagePath, InstallOptions{})
	if err != nil {
		t.Fatalf("Install() error = %v", err)
	}
	if result.Manifest.ID != "org.example.Editor" {
		t.Errorf("app ID = %q, want AppStream ID", result.Manifest.ID)
	}
	if result.Manifest.IdentitySource != manifest.IdentityAppStream {
		t.Errorf("identity source = %q, want appstream", result.Manifest.IdentitySource)
	}
	if result.Manifest.CommandName != "test-editor" {
		t.Errorf("command name = %q, want test-editor", result.Manifest.CommandName)
	}
	if !result.SourceRemoved {
		t.Error("SourceRemoved = false, want move-after-success")
	}
	if _, err := os.Stat(imagePath); !os.IsNotExist(err) {
		t.Errorf("source file remains after successful move, stat error = %v", err)
	}
	if _, err := os.Stat(result.PayloadPath); err != nil {
		t.Fatalf("managed payload missing: %v", err)
	}
	if info, err := os.Stat(result.PayloadPath); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("managed payload mode = %v, error = %v; want 0700", info, err)
	}
	if _, err := os.Stat(filepath.Join(dataHome, "applications", result.Manifest.DesktopEntry)); err != nil {
		t.Errorf("menu launcher missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(desktopDir, result.Manifest.DesktopEntry)); err != nil {
		t.Errorf("Desktop shortcut missing: %v", err)
	}
	if loaded, err := manager.Info(result.Manifest.ID); err != nil || !loaded.PayloadExists {
		t.Errorf("Info() = %#v, error = %v; want intact payload", loaded, err)
	}
}

func TestInstallDeduplicatesExactBytesAndHonorsCopy(t *testing.T) {
	firstPath := makeManagerAppImage(t, "Duplicate.AppImage", "org.example.Duplicate", "1.0")
	dataHome := t.TempDir()
	manager, err := New(dataHome, "", config.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	copySource := true
	first, err := manager.Install(firstPath, InstallOptions{Copy: &copySource})
	if err != nil {
		t.Fatal(err)
	}
	if first.SourceRemoved {
		t.Fatal("first install removed source despite --copy")
	}
	secondPath := filepath.Join(t.TempDir(), "same bytes.AppImage")
	bytes, err := os.ReadFile(firstPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(secondPath, bytes, 0o600); err != nil {
		t.Fatal(err)
	}
	second, err := manager.Install(secondPath, InstallOptions{})
	if err != nil {
		t.Fatalf("duplicate Install() error = %v", err)
	}
	if !second.Duplicate || second.Manifest.ID != first.Manifest.ID {
		t.Errorf("duplicate result = (duplicate %t, ID %q), want original ID %q",
			second.Duplicate, second.Manifest.ID, first.Manifest.ID)
	}
	if !second.SourceRemoved {
		t.Error("duplicate source was not removed in move mode")
	}
	entries, err := manager.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Errorf("managed inventory has %d entries, want one", len(entries))
	}
}

func TestInstallReplacementRequiresConsentAndPreservesOldPayloadUntilCommit(t *testing.T) {
	firstPath := makeManagerAppImage(t, "Test Editor.AppImage", "org.example.TestEditor", "1.0")
	dataHome := t.TempDir()
	manager, err := New(dataHome, "", config.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	copySource := true
	first, err := manager.Install(firstPath, InstallOptions{Copy: &copySource})
	if err != nil {
		t.Fatal(err)
	}
	oldPayload, err := os.ReadFile(first.PayloadPath)
	if err != nil {
		t.Fatal(err)
	}

	replacementPath := makeManagerAppImage(t, "Test Editor 2.AppImage", "org.example.TestEditor", "2.0")
	if _, err := manager.Install(replacementPath, InstallOptions{Copy: &copySource}); err == nil {
		t.Fatal("Install() error = nil, want explicit replacement consent")
	}
	current, err := os.ReadFile(first.PayloadPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(current) != string(oldPayload) {
		t.Error("rejected replacement changed the current payload")
	}
	if _, err := os.Stat(replacementPath); err != nil {
		t.Errorf("rejected replacement removed its source: %v", err)
	}

	result, err := manager.Install(replacementPath, InstallOptions{Copy: &copySource, Replace: true})
	if err != nil {
		t.Fatalf("consented replacement Install() error = %v", err)
	}
	if result.Manifest.ID != first.Manifest.ID || result.Manifest.Version == nil || *result.Manifest.Version != "2.0" {
		t.Errorf("replacement manifest = %#v, want same ID and version 2.0", result.Manifest)
	}
	if result.Manifest.CommandName != first.Manifest.CommandName {
		t.Errorf("replacement changed command from %q to %q", first.Manifest.CommandName, result.Manifest.CommandName)
	}
	current, err = os.ReadFile(result.PayloadPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(current) == string(oldPayload) {
		t.Error("consented replacement left the old payload in place")
	}
}

type failOnceIntegrator struct {
	inner desktopIntegrator
	fail  int
}

func (integrator *failOnceIntegrator) Prepare(app desktop.App, options desktop.Options) (desktop.Plan, error) {
	return integrator.inner.Prepare(app, options)
}

func (integrator *failOnceIntegrator) Stage(plan desktop.Plan) (*desktop.StagedPlan, error) {
	return integrator.inner.Stage(plan)
}

func (integrator *failOnceIntegrator) Commit(staged *desktop.StagedPlan) ([]string, error) {
	if integrator.fail > 0 {
		integrator.fail--
		return nil, errors.New("simulated integration failure")
	}
	return integrator.inner.Commit(staged)
}

func newFailOnceIntegrator(t *testing.T, dataHome, desktopDir string, failures int) desktopIntegrator {
	t.Helper()
	inner, err := desktop.NewIntegrator(dataHome, desktopDir)
	if err != nil {
		t.Fatal(err)
	}
	return &failOnceIntegrator{inner: inner, fail: failures}
}

type mutatingInspector struct {
	inner       inspector
	source      string
	replacement []byte
	mutated     bool
}

func (inspector *mutatingInspector) Inspect(path string) (appimage.Image, error) {
	image, err := inspector.inner.Inspect(path)
	if err == nil && !inspector.mutated && path == inspector.source {
		inspector.mutated = true
		if writeErr := os.WriteFile(inspector.source, inspector.replacement, 0o600); writeErr != nil {
			return appimage.Image{}, writeErr
		}
	}
	return image, err
}

func TestInstallRejectsSourceChangedBetweenInspectionAndStaging(t *testing.T) {
	source := makeManagerAppImage(t, "Original.AppImage", "org.example.Original", "1.0")
	replacementPath := makeManagerAppImage(t, "Replacement.AppImage", "org.example.Replacement", "2.0")
	replacement, err := os.ReadFile(replacementPath)
	if err != nil {
		t.Fatal(err)
	}
	dataHome := t.TempDir()
	imageInspector := &mutatingInspector{
		inner:       appimageInspector{},
		source:      source,
		replacement: replacement,
	}
	manager, err := newWithAdapters(dataHome, "", config.Defaults(), imageInspector, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Install(source, InstallOptions{}); err == nil ||
		!strings.Contains(err.Error(), "source changed while it was being imported") {
		t.Fatalf("Install() error = %v, want source-change rejection", err)
	}
	items, err := manager.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 0 {
		t.Errorf("changed-source install registered %#v", items)
	}
	staging, err := filepath.Glob(filepath.Join(manager.StoreRoot(), ".staging", "*.tmp"))
	if err != nil {
		t.Fatal(err)
	}
	if len(staging) != 0 {
		t.Errorf("changed-source install left staging files behind: %v", staging)
	}
}

func TestIncompleteReplacementKeepsIconRepairable(t *testing.T) {
	dataHome := t.TempDir()
	desktopDir := filepath.Join(t.TempDir(), "Desktop")
	if err := os.Mkdir(desktopDir, 0o700); err != nil {
		t.Fatal(err)
	}
	normal, err := New(dataHome, desktopDir, config.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	copySource := true
	first := makeManagerAppImageWithIcon(t, "Icon App.AppImage", "org.example.IconApp", "1.0", true)
	installed, err := normal.Install(first, InstallOptions{Copy: &copySource})
	if err != nil {
		t.Fatal(err)
	}
	if installed.Manifest.IconSHA256 == "" {
		t.Fatal("fixture did not produce a managed icon")
	}
	oldIconHash := installed.Manifest.IconSHA256

	failing, err := newWithAdapters(dataHome, desktopDir, config.Defaults(), nil,
		newFailOnceIntegrator(t, dataHome, desktopDir, 1))
	if err != nil {
		t.Fatal(err)
	}
	replacement := makeManagerAppImageWithIcon(t, "Icon App 2.AppImage", "org.example.IconApp", "2.0", true)
	result, err := failing.Install(replacement, InstallOptions{Copy: &copySource, Replace: true})
	if err != nil {
		t.Fatal(err)
	}
	if !result.IntegrationIncomplete {
		t.Fatal("incomplete integration was not reported")
	}
	if result.Manifest.IconSHA256 != oldIconHash {
		t.Errorf("manifest icon digest = %q, want previous %q", result.Manifest.IconSHA256, oldIconHash)
	}

	repairer, err := New(dataHome, desktopDir, config.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	results, err := repairer.Repair(installed.Manifest.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 || results[0].Err != nil || !results[0].Repaired {
		t.Fatalf("Repair() = %#v, error = %v, want one repaired app", results, err)
	}
}

func TestReplacingGeneratedIdentityRequiresExplicitID(t *testing.T) {
	first := makeAmbiguousManagerAppImage(t, "No Identity.AppImage")
	manager, err := New(t.TempDir(), "", config.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	copySource := true
	installed, err := manager.Install(first, InstallOptions{Copy: &copySource})
	if err != nil {
		t.Fatal(err)
	}
	if installed.Manifest.IdentitySource != manifest.IdentityGenerated {
		t.Fatalf("identity source = %q, want generated", installed.Manifest.IdentitySource)
	}
	oldPayload, err := os.ReadFile(installed.PayloadPath)
	if err != nil {
		t.Fatal(err)
	}

	replacement := makeAmbiguousManagerAppImage(t, "No Identity 2.AppImage")
	if _, err := manager.Install(replacement, InstallOptions{Copy: &copySource, Replace: true}); err == nil ||
		!strings.Contains(err.Error(), "--id") {
		t.Fatalf("Install(replace without --id) error = %v, want explicit-ID guidance", err)
	}
	items, err := manager.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 {
		t.Fatalf("inventory has %d apps after rejected replacement, want 1", len(items))
	}
	current, err := os.ReadFile(installed.PayloadPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(current, oldPayload) {
		t.Error("rejected replacement changed the original payload")
	}

	result, err := manager.Install(replacement, InstallOptions{
		Copy: &copySource, Replace: true, ID: installed.Manifest.ID,
	})
	if err != nil {
		t.Fatalf("Install(explicit --id) error = %v", err)
	}
	if result.Manifest.ID != installed.Manifest.ID {
		t.Errorf("replacement ID = %q, want %q", result.Manifest.ID, installed.Manifest.ID)
	}
}

func TestReplacementPreservesForcedIntegrationOverride(t *testing.T) {
	source := makeManagerAppImage(t, "Forced Integration.AppImage", "org.example.ForcedIntegration", "1.0")
	manager, err := New(t.TempDir(), "", config.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	copySource := true
	first, err := manager.Install(source, InstallOptions{Copy: &copySource, ForceIntegration: true})
	if err != nil {
		t.Fatal(err)
	}
	if !first.Manifest.IntegrationOverride {
		t.Fatal("first install did not persist the integration override")
	}
	replacement := makeManagerAppImage(t, "Forced Integration 2.AppImage", "org.example.ForcedIntegration", "2.0")
	second, err := manager.Install(replacement, InstallOptions{Copy: &copySource, Replace: true})
	if err != nil {
		t.Fatal(err)
	}
	if !second.Manifest.IntegrationOverride {
		t.Error("replacement lost the persisted integration override")
	}
}

func TestInstallCommandChangeRequiresRename(t *testing.T) {
	first := makeManagerAppImage(t, "Command Change.AppImage", "org.example.CommandChange", "1.0")
	manager, err := New(t.TempDir(), "", config.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	copySource := true
	installed, err := manager.Install(first, InstallOptions{
		Copy: &copySource, CommandName: "command-change",
	})
	if err != nil {
		t.Fatal(err)
	}
	oldPayload, err := os.ReadFile(installed.PayloadPath)
	if err != nil {
		t.Fatal(err)
	}
	replacement := makeManagerAppImage(t, "Command Change 2.AppImage", "org.example.CommandChange", "2.0")
	if _, err := manager.Install(replacement, InstallOptions{
		Copy: &copySource, Replace: true, CommandName: "renamed-command-change",
	}); err == nil || !strings.Contains(err.Error(), "rename") {
		t.Fatalf("Install() error = %v, want rename guidance", err)
	}
	current, err := os.ReadFile(installed.PayloadPath)
	if err != nil {
		t.Fatalf("old payload missing after refused command change: %v", err)
	}
	if !bytes.Equal(current, oldPayload) {
		t.Error("old payload changed after refused command change")
	}
	orphan, _ := manager.store.PayloadPath("renamed-command-change")
	if _, err := os.Lstat(orphan); !os.IsNotExist(err) {
		t.Errorf("orphan payload created, stat error = %v", err)
	}
}

func TestInstallRejectsMoveOfSymlinkButAllowsCopy(t *testing.T) {
	target := makeManagerAppImage(t, "SymlinkTarget.AppImage", "org.example.Symlink", "1.0")
	link := filepath.Join(t.TempDir(), "Symlink.AppImage")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	manager, err := New(t.TempDir(), "", config.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Install(link, InstallOptions{}); err == nil {
		t.Fatal("Install() error = nil, want symlink move refusal")
	}
	copySource := true
	result, err := manager.Install(link, InstallOptions{Copy: &copySource})
	if err != nil {
		t.Fatalf("Install(--copy symlink) error = %v", err)
	}
	if _, err := os.Lstat(link); err != nil {
		t.Errorf("copy install changed symlink: %v", err)
	}
	if _, err := os.Stat(result.PayloadPath); err != nil {
		t.Errorf("copy install did not create managed payload: %v", err)
	}
}

func TestDeriveIdentityAndCommandSlug(t *testing.T) {
	for _, test := range []struct {
		name     string
		metadata struct {
			appStream string
			xName     string
			desktop   string
		}
		wantSource manifest.IdentitySource
		wantID     string
	}{
		{name: "AppStream", metadata: struct {
			appStream string
			xName     string
			desktop   string
		}{appStream: "org.example.App"}, wantSource: manifest.IdentityAppStream, wantID: "org.example.App"},
		{name: "X-AppImage", metadata: struct {
			appStream string
			xName     string
			desktop   string
		}{xName: "org.example.App"}, wantSource: manifest.IdentityXAppImage, wantID: "org.example.App"},
		{name: "desktop", metadata: struct {
			appStream string
			xName     string
			desktop   string
		}{desktop: "Example.desktop"}, wantSource: manifest.IdentityDesktop, wantID: "Example.desktop"},
	} {
		t.Run(test.name, func(t *testing.T) {
			metadata := appimageMetadata(test.metadata.appStream, test.metadata.xName, test.metadata.desktop)
			got, err := deriveIdentity(metadata, "", nil)
			if err != nil {
				t.Fatal(err)
			}
			if got.Source != test.wantSource || got.ID != test.wantID {
				t.Errorf("identity = %#v, want (%q, %q)", got, test.wantSource, test.wantID)
			}
		})
	}
	t.Run("command slug", func(t *testing.T) {
		if got := commandSlug("Éditor / Text & Tools.AppImage"); got != "editor-text-tools" {
			t.Errorf("commandSlug() = %q, want accent-folded ASCII-safe slug", got)
		}
		if got := commandSlug("Café Editor.APPIMAGE"); got != "cafe-editor" {
			t.Errorf("commandSlug(upper-case suffix) = %q, want cafe-editor", got)
		}
	})
}

func TestShellKeywordsAndBuiltinsAreReservedCommandNames(t *testing.T) {
	for _, name := range []string{"if", "function", "and", "switch", "read", "history", "echo", "ulimit", "omai", "repair", "check-updates"} {
		if !isReservedCommand(name) {
			t.Errorf("isReservedCommand(%q) = false, want true", name)
		}
	}
	if isReservedCommand("editor") {
		t.Error("isReservedCommand(editor) = true, want false")
	}
}

func makeAmbiguousManagerAppImage(t *testing.T, fileName string) string {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(executable)
	if err != nil {
		t.Fatal(err)
	}
	copy(data[8:11], []byte{'A', 'I', 2})
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "AppRun"), []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	squashPath := filepath.Join(t.TempDir(), "filesystem.squashfs")
	if err := squashfs.BuildFromDir(squashPath, root, squashfs.BuildOptions{Uncompressed: true}); err != nil {
		t.Fatalf("build SquashFS fixture: %v", err)
	}
	squashData, err := os.ReadFile(squashPath)
	if err != nil {
		t.Fatal(err)
	}
	data = append(data, squashData...)
	path := filepath.Join(t.TempDir(), fileName)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func makeManagerAppImage(t *testing.T, fileName, appID, version string) string {
	t.Helper()
	return makeManagerAppImageWithIcon(t, fileName, appID, version, false)
}

func makeManagerAppImageWithIcon(t *testing.T, fileName, appID, version string, withIcon bool) string {
	t.Helper()
	return makeNamedManagerAppImage(t, fileName, appID, version, "Test Editor", withIcon)
}

func makeNamedManagerAppImage(t *testing.T, fileName, appID, version, displayName string, withIcon bool) string {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(executable)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) < 64 {
		t.Fatal("test executable is too small to contain an ELF64 header")
	}
	copy(data[8:11], []byte{'A', 'I', 2})

	root := t.TempDir()
	desktopEntry := fmt.Sprintf("[Desktop Entry]\nName=%s\nIcon=editor\nX-AppImage-Name=%s\n", displayName, appID)
	desktopFileName := "TestEditor.desktop"
	if appID == "" {
		// A space makes the desktop file ID invalid as an app ID, forcing the
		// generated local.<slug>.<hash> identity used by real images without
		// usable metadata.
		desktopFileName = "Test Editor.desktop"
	}
	if err := os.WriteFile(filepath.Join(root, desktopFileName), []byte(desktopEntry), 0o600); err != nil {
		t.Fatal(err)
	}
	metainfoDir := filepath.Join(root, "usr", "share", "metainfo")
	if err := os.MkdirAll(metainfoDir, 0o700); err != nil {
		t.Fatal(err)
	}
	appstream := fmt.Sprintf(`<component type="desktop-application"><id>%s</id><name>%s</name><releases><release version="%s"/></releases></component>`, appID, displayName, version)
	if err := os.WriteFile(filepath.Join(metainfoDir, "test-editor.metainfo.xml"), []byte(appstream), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "AppRun"), []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if withIcon {
		var icon bytes.Buffer
		if err := png.Encode(&icon, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, ".DirIcon"), icon.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	squashPath := filepath.Join(t.TempDir(), "filesystem.squashfs")
	if err := squashfs.BuildFromDir(squashPath, root, squashfs.BuildOptions{Uncompressed: true}); err != nil {
		t.Fatalf("build SquashFS fixture: %v", err)
	}
	squashData, err := os.ReadFile(squashPath)
	if err != nil {
		t.Fatal(err)
	}
	data = append(data, squashData...)

	path := filepath.Join(t.TempDir(), fileName)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func appimageMetadata(appStreamID, xAppImageName, desktopFileID string) appimage.Metadata {
	return appimage.Metadata{
		DisplayName:   "Editor",
		AppStreamID:   appStreamID,
		XAppImageName: xAppImageName,
		DesktopFileID: desktopFileID,
	}
}

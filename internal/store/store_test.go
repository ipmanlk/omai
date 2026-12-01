package store

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"omai/internal/manifest"
)

func TestCommitStoresPayloadAndManifestPrivately(t *testing.T) {
	store := newTestStore(t)
	staged, err := store.StagePayload(bytes.NewReader([]byte("complete AppImage bytes")))
	if err != nil {
		t.Fatalf("StagePayload() error = %v", err)
	}
	value := testManifest(staged.SHA256)
	if err := store.Commit(staged, value, false); err != nil {
		t.Fatalf("Commit() error = %v", err)
	}

	payloadPath := mustPayloadPath(t, store, value.CommandName)
	payload, err := os.ReadFile(payloadPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(payload) != "complete AppImage bytes" {
		t.Errorf("payload = %q, want staged bytes", payload)
	}
	assertMode(t, payloadPath, 0o700)

	manifestPath := mustManifestPath(t, store, value.ID)
	assertMode(t, manifestPath, 0o600)
	loaded, err := store.Load(value.ID)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if loaded.SHA256 != staged.SHA256 {
		t.Errorf("loaded digest = %q, want %q", loaded.SHA256, staged.SHA256)
	}
	entries, err := store.List()
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if len(entries) != 1 || entries[0].ID != value.ID {
		t.Errorf("List() = %#v, want one manifest for %q", entries, value.ID)
	}
}

func TestCommitReplacesOnlyTheCurrentAppsPayload(t *testing.T) {
	store := newTestStore(t)
	first, err := store.StagePayload(bytes.NewReader([]byte("old payload")))
	if err != nil {
		t.Fatal(err)
	}
	value := testManifest(first.SHA256)
	if err := store.Commit(first, value, false); err != nil {
		t.Fatal(err)
	}

	second, err := store.StagePayload(bytes.NewReader([]byte("new payload")))
	if err != nil {
		t.Fatal(err)
	}
	value.SHA256 = second.SHA256
	if err := store.Commit(second, value, true); err != nil {
		t.Fatalf("replacement Commit() error = %v", err)
	}
	payloadPath := mustPayloadPath(t, store, value.CommandName)
	payload, err := os.ReadFile(payloadPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(payload) != "new payload" {
		t.Errorf("payload after replacement = %q, want new payload", payload)
	}
	loaded, err := store.Load(value.ID)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.SHA256 != second.SHA256 {
		t.Errorf("manifest digest = %q, want %q", loaded.SHA256, second.SHA256)
	}
}

func TestCommitRefusesUnownedPayloadEvenWithReplaceConsent(t *testing.T) {
	store := newTestStore(t)
	if err := store.Initialize(); err != nil {
		t.Fatal(err)
	}
	payloadPath := filepath.Join(store.Root(), "editor")
	if err := os.WriteFile(payloadPath, []byte("user file"), 0o600); err != nil {
		t.Fatal(err)
	}
	staged, err := store.StagePayload(bytes.NewReader([]byte("new image")))
	if err != nil {
		t.Fatal(err)
	}
	value := testManifest(staged.SHA256)
	if err := store.Commit(staged, value, true); err == nil {
		t.Fatal("Commit() error = nil, want unowned-file collision")
	}
	got, err := os.ReadFile(payloadPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "user file" {
		t.Errorf("unowned file changed to %q", got)
	}
	if _, err := os.Stat(staged.Path); err != nil {
		t.Errorf("rejected staged payload should remain available for cleanup: %v", err)
	}
}

func TestCommitRejectsCorruptedStageBeforeTouchingCurrentInstall(t *testing.T) {
	store := newTestStore(t)
	first, err := store.StagePayload(bytes.NewReader([]byte("known good")))
	if err != nil {
		t.Fatal(err)
	}
	value := testManifest(first.SHA256)
	if err := store.Commit(first, value, false); err != nil {
		t.Fatal(err)
	}

	second, err := store.StagePayload(bytes.NewReader([]byte("new bytes")))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(second.Path, []byte("tampered"), 0o700); err != nil {
		t.Fatal(err)
	}
	value.SHA256 = second.SHA256
	if err := store.Commit(second, value, true); err == nil {
		t.Fatal("Commit() error = nil, want digest mismatch")
	}
	payloadPath := mustPayloadPath(t, store, value.CommandName)
	got, err := os.ReadFile(payloadPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "known good" {
		t.Errorf("existing payload changed to %q", got)
	}
}

func TestCommitRejectsManifestDigestMismatch(t *testing.T) {
	store := newTestStore(t)
	staged, err := store.StagePayload(bytes.NewReader([]byte("payload bytes")))
	if err != nil {
		t.Fatal(err)
	}
	value := testManifest(staged.SHA256)
	value.SHA256 = strings.Repeat("a", 64)
	if err := store.Commit(staged, value, false); err == nil {
		t.Fatal("Commit() error = nil, want manifest/payload digest mismatch")
	}
	payloadPath := mustPayloadPath(t, store, value.CommandName)
	if _, err := os.Lstat(payloadPath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("mismatched commit wrote a payload, stat error = %v", err)
	}
	manifestPath := mustManifestPath(t, store, value.ID)
	if _, err := os.Lstat(manifestPath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("mismatched commit wrote a manifest, stat error = %v", err)
	}
}

func TestCommitRefusesCommandNameChangeForExistingApp(t *testing.T) {
	store := newTestStore(t)
	first, err := store.StagePayload(bytes.NewReader([]byte("old payload")))
	if err != nil {
		t.Fatal(err)
	}
	value := testManifest(first.SHA256)
	if err := store.Commit(first, value, false); err != nil {
		t.Fatal(err)
	}
	second, err := store.StagePayload(bytes.NewReader([]byte("new payload")))
	if err != nil {
		t.Fatal(err)
	}
	value.SHA256 = second.SHA256
	value.CommandName = "renamed-editor"
	if err := store.Commit(second, value, true); err == nil {
		t.Fatal("Commit() error = nil, want command-name change refusal")
	}
	oldPath := mustPayloadPath(t, store, "editor")
	got, err := os.ReadFile(oldPath)
	if err != nil {
		t.Fatalf("old payload missing after refused rename: %v", err)
	}
	if string(got) != "old payload" {
		t.Errorf("old payload changed to %q", got)
	}
	newPath := mustPayloadPath(t, store, "renamed-editor")
	if _, err := os.Lstat(newPath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("orphan payload created at %q, stat error = %v", newPath, err)
	}
	loaded, err := store.Load(value.ID)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.CommandName != "editor" {
		t.Errorf("manifest command = %q, want editor", loaded.CommandName)
	}
}

func TestInitializeRejectsSymlinkedStoreRoot(t *testing.T) {
	directory := t.TempDir()
	target := filepath.Join(directory, "real-store")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(directory, "store-link")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	store, err := New(link)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Initialize(); err == nil {
		t.Fatal("Initialize() error = nil, want symlink-root error")
	}
}

func TestLockRejectsSymlinkedLockFile(t *testing.T) {
	store := newTestStore(t)
	if err := store.Initialize(); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "target")
	if err := os.WriteFile(target, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	lockPath := filepath.Join(store.lockDir, "org.example.Editor.lock")
	if err := os.Symlink(target, lockPath); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if _, err := store.Lock("org.example.Editor"); err == nil {
		t.Fatal("Lock() error = nil, want symlink refusal")
	}
}

func TestLoadRejectsManifestSymlink(t *testing.T) {
	store := newTestStore(t)
	if err := store.Initialize(); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "manifest.json")
	if err := os.WriteFile(target, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	manifestPath := mustManifestPath(t, store, "org.example.Editor")
	if err := os.Symlink(target, manifestPath); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if _, err := store.Load("org.example.Editor"); err == nil {
		t.Fatal("Load() error = nil, want symlink refusal")
	}
}

func TestStageDiscardRequiresOwnedStagingPath(t *testing.T) {
	store := newTestStore(t)
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(outside, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := store.DiscardStage(StagedPayload{Path: outside}); err == nil {
		t.Fatal("DiscardStage() error = nil, want path containment refusal")
	}
	if _, err := os.Stat(outside); err != nil {
		t.Errorf("outside file was removed: %v", err)
	}
}

func TestLockCanBeAcquiredAndReleased(t *testing.T) {
	store := newTestStore(t)
	lock, err := store.Lock("org.example.Editor")
	if err != nil {
		t.Fatal(err)
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	// A second Close is a no-op by contract.
	if err := lock.Close(); err != nil {
		t.Errorf("second Close() error = %v, want nil", err)
	}
}

func mustPayloadPath(t *testing.T, store *Store, command string) string {
	t.Helper()
	path, err := store.PayloadPath(command)
	if err != nil {
		t.Fatalf("PayloadPath(%q): %v", command, err)
	}
	return path
}

func mustManifestPath(t *testing.T, store *Store, id string) string {
	t.Helper()
	path, err := store.ManifestPath(id)
	if err != nil {
		t.Fatalf("ManifestPath(%q): %v", id, err)
	}
	return path
}

func newTestStore(t *testing.T) *Store {
	t.Helper()
	store, err := New(filepath.Join(t.TempDir(), "appimages"))
	if err != nil {
		t.Fatal(err)
	}
	return store
}

func testManifest(digest string) manifest.Manifest {
	return manifest.Manifest{
		SchemaVersion:  manifest.SchemaVersion,
		ID:             "org.example.Editor",
		DisplayName:    "Editor",
		CommandName:    "editor",
		SHA256:         digest,
		InstalledAt:    time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC),
		IdentitySource: manifest.IdentityAppStream,
		DesktopEntry:   "omai-org.example.Editor.desktop",
	}
}

func assertMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != want {
		t.Errorf("mode for %q = %#o, want %#o", path, got, want)
	}
}

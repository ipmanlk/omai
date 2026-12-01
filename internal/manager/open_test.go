package manager

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
	"omai/internal/appimage"
	"omai/internal/config"
)

type recordingRunner struct {
	path         string
	args         []string
	err          error
	observedMode os.FileMode
}

func (runner *recordingRunner) Exec(path string, args []string) error {
	runner.path = path
	runner.args = append([]string(nil), args...)
	if info, err := os.Stat(path); err == nil {
		runner.observedMode = info.Mode().Perm()
	}
	return runner.err
}

func TestNoExecFilesystemPreventsLaunchAndExplainsRemediation(t *testing.T) {
	source := makeManagerAppImage(t, "Noexec AppImage.AppImage", "org.example.Noexec", "1.0")
	if err := os.Chmod(source, 0o640); err != nil {
		t.Fatal(err)
	}
	manager, err := New(t.TempDir(), "", config.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	manager.fsFlags = func(string) (int64, error) { return unix.ST_NOEXEC, nil }
	runner := &recordingRunner{}
	manager.runner = runner

	target, err := manager.InspectOpenTarget(source)
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.RunOnce(target); err == nil || !strings.Contains(err.Error(), "noexec") {
		t.Fatalf("RunOnce() error = %v, want actionable noexec error", err)
	}
	if runner.path != "" {
		t.Errorf("RunOnce invoked runner on noexec filesystem: %q", runner.path)
	}
	info, err := os.Stat(source)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o640 {
		t.Errorf("noexec RunOnce changed source mode to %04o", info.Mode().Perm())
	}

	copySource := true
	installed, err := manager.Install(source, InstallOptions{Copy: &copySource})
	if err != nil {
		t.Fatal(err)
	}
	if len(installed.Warnings) == 0 || !strings.Contains(installed.Warnings[0], "noexec") {
		t.Errorf("install warnings = %q, want noexec warning", installed.Warnings)
	}
	managedTarget, err := manager.InspectOpenTarget(installed.PayloadPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.RunManaged(managedTarget); err == nil || !strings.Contains(err.Error(), "noexec") {
		t.Fatalf("RunManaged() error = %v, want actionable noexec error", err)
	}
	if runner.path != "" {
		t.Errorf("RunManaged invoked runner on noexec filesystem: %q", runner.path)
	}
}

func TestRunOncePreservesSourceAndRestoresPermissionsOnExecFailure(t *testing.T) {
	source := makeManagerAppImage(t, "RunOnce.AppImage", "org.example.RunOnce", "1.0")
	if err := os.Chmod(source, 0o640); err != nil {
		t.Fatal(err)
	}
	manager, err := New(t.TempDir(), "", config.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	runner := &recordingRunner{err: errors.New("exec failed")}
	manager.runner = runner
	target, err := manager.InspectOpenTarget(source)
	if err != nil {
		t.Fatal(err)
	}
	if !target.NeedsExecute || target.Managed {
		t.Fatalf("InspectOpenTarget() = %#v, want unmanaged non-executable file", target)
	}
	if err := manager.RunOnce(target); err == nil {
		t.Fatal("RunOnce() error = nil, want exec error")
	}
	if runner.path != target.Path {
		t.Errorf("runner path = %q, want original source %q", runner.path, target.Path)
	}
	info, err := os.Stat(source)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o640 {
		t.Errorf("source permissions after failed exec = %04o, want 0640", info.Mode().Perm())
	}
	if _, err := os.Stat(filepath.Join(manager.StoreRoot(), ".metadata")); !os.IsNotExist(err) {
		t.Errorf("RunOnce created managed metadata, stat error = %v", err)
	}
}

func TestRunOnceAddsOnlyOwnerExecutePermission(t *testing.T) {
	source := makeManagerAppImage(t, "RunOnceExecutable.AppImage", "org.example.RunOnceExecutable", "1.0")
	if err := os.Chmod(source, 0o640); err != nil {
		t.Fatal(err)
	}
	manager, err := New(t.TempDir(), "", config.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	runner := &recordingRunner{err: errors.New("exec failed")}
	manager.runner = runner
	target, err := manager.InspectOpenTarget(source)
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.RunOnce(target); err == nil {
		t.Fatal("RunOnce() error = nil, want fake exec error")
	}
	if runner.observedMode != 0o740 {
		t.Errorf("permissions at launch = %04o, want only owner execute added to 0640", runner.observedMode)
	}
	info, err := os.Stat(source)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o640 {
		t.Errorf("permissions after failed exec = %04o, want restored 0640", info.Mode().Perm())
	}
	if runner.path != target.Path {
		t.Errorf("runner path = %q, want %q", runner.path, target.Path)
	}
}

func TestRunManagedUsesCanonicalPayloadAndRejectsWrongArchitecture(t *testing.T) {
	source := makeManagerAppImage(t, "ManagedLaunch.AppImage", "org.example.ManagedLaunch", "1.0")
	manager, err := New(t.TempDir(), "", config.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	copySource := true
	installed, err := manager.Install(source, InstallOptions{Copy: &copySource})
	if err != nil {
		t.Fatal(err)
	}
	runner := &recordingRunner{err: errors.New("exec failed")}
	manager.runner = runner
	target, err := manager.InspectOpenTarget(installed.PayloadPath)
	if err != nil {
		t.Fatal(err)
	}
	if !target.Managed {
		t.Fatalf("InspectOpenTarget() Managed = false, want true")
	}
	if err := manager.RunManaged(target); err == nil {
		t.Fatal("RunManaged() error = nil, want fake exec-returned error")
	}
	if runner.path != installed.PayloadPath {
		t.Errorf("runner path = %q, want canonical payload %q", runner.path, installed.PayloadPath)
	}

	manager.hostArch = appimage.ARM64
	runner.path = ""
	if err := manager.RunManaged(target); err == nil {
		t.Fatal("RunManaged() error = nil, want architecture mismatch")
	}
	if runner.path != "" {
		t.Errorf("runner invoked for architecture mismatch with path %q", runner.path)
	}
}

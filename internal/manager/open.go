package manager

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
	"omai/internal/appimage"
)

type OpenTarget struct {
	Path         string
	Managed      bool
	Architecture appimage.Architecture
	NeedsExecute bool
}

// InspectOpenTarget validates the selected AppImage without executing or
// modifying it, and resolves paths that already name a registered payload.
func (manager *Manager) InspectOpenTarget(source string) (OpenTarget, error) {
	path, _, _, err := resolveSource(source, true)
	if err != nil {
		return OpenTarget{}, err
	}
	image, err := manager.inspector.Inspect(path)
	if err != nil {
		return OpenTarget{}, err
	}
	manifests, err := manager.store.List()
	if err != nil {
		return OpenTarget{}, err
	}
	for _, value := range manifests {
		payloadPath, err := manager.store.PayloadPath(value.CommandName)
		if err != nil {
			return OpenTarget{}, err
		}
		if samePath(path, payloadPath) {
			intact, err := manager.payloadMatches(value)
			if err != nil {
				return OpenTarget{}, err
			}
			if !intact {
				return OpenTarget{}, fmt.Errorf("managed payload for %q is missing or has changed; run `omai repair` or `omai relink`", value.ID)
			}
			return OpenTarget{
				Path:         payloadPath,
				Managed:      true,
				Architecture: image.Architecture,
			}, nil
		}
	}
	info, err := os.Stat(path)
	if err != nil {
		return OpenTarget{}, fmt.Errorf("inspect open target %q: %w", path, err)
	}
	return OpenTarget{
		Path:         path,
		Architecture: image.Architecture,
		NeedsExecute: info.Mode().Perm()&0o111 == 0,
	}, nil
}

// RunOnce adds only owner-execute permission when necessary and launches the
// selected unmanaged image. It does not register or relocate the file.
func (manager *Manager) RunOnce(target OpenTarget) error {
	if target.Managed {
		return errors.New("RunOnce cannot be used for a registered managed payload")
	}
	image, err := manager.inspector.Inspect(target.Path)
	if err != nil {
		return err
	}
	if err := manager.checkLaunchArchitecture(image.Architecture); err != nil {
		return err
	}
	info, err := os.Stat(target.Path)
	if err != nil {
		return fmt.Errorf("inspect run-once file %q: %w", target.Path, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("run-once file %q is not a regular file", target.Path)
	}
	if err := manager.checkLaunchFilesystem(target.Path); err != nil {
		return err
	}
	changedMode := info.Mode().Perm()&0o111 == 0
	if changedMode {
		if err := os.Chmod(target.Path, info.Mode().Perm()|0o100); err != nil {
			return fmt.Errorf("make run-once AppImage executable by its owner: %w", err)
		}
	}
	if err := manager.runner.Exec(target.Path, nil); err != nil {
		if changedMode {
			current, statErr := os.Stat(target.Path)
			if statErr == nil && os.SameFile(info, current) {
				if chmodErr := os.Chmod(target.Path, info.Mode().Perm()); chmodErr != nil {
					err = errors.Join(err, chmodErr)
				}
			}
		}
		return err
	}
	return nil
}

// RunManaged launches a validated managed target without an open prompt.
func (manager *Manager) RunManaged(target OpenTarget) error {
	if !target.Managed {
		return errors.New("RunManaged requires a registered managed payload")
	}
	if err := manager.checkLaunchArchitecture(target.Architecture); err != nil {
		return err
	}
	if err := manager.checkLaunchFilesystem(target.Path); err != nil {
		return err
	}
	return manager.runner.Exec(target.Path, nil)
}

func (manager *Manager) checkLaunchArchitecture(architecture appimage.Architecture) error {
	if architecture != manager.hostArch {
		return fmt.Errorf("cannot launch %s AppImage on this %s host; OMAI does not emulate architectures", architecture, manager.hostArch)
	}
	return nil
}

func (manager *Manager) filesystemIsNoExec(path string) bool {
	if manager.fsFlags == nil {
		return false
	}
	flags, err := manager.fsFlags(path)
	return err == nil && flags&unix.ST_NOEXEC != 0
}

func (manager *Manager) checkLaunchFilesystem(path string) error {
	if manager.filesystemIsNoExec(path) {
		return fmt.Errorf("cannot launch AppImage from %q because its filesystem is mounted noexec; move the image or managed store to a filesystem that permits execution, then relink or reinstall it", path)
	}
	return nil
}

func filesystemMountFlags(path string) (int64, error) {
	var stats unix.Statfs_t
	probePath := existingFilesystemPath(path)
	if err := unix.Statfs(probePath, &stats); err != nil {
		return 0, err
	}
	return stats.Flags, nil
}

func existingFilesystemPath(path string) string {
	path = filepath.Clean(path)
	for {
		info, err := os.Stat(path)
		if err == nil {
			if info.IsDir() {
				return path
			}
			return filepath.Dir(path)
		}
		parent := filepath.Dir(path)
		if parent == path {
			return path
		}
		path = parent
	}
}

package launcher

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

type Runner interface {
	Exec(path string, arguments []string) error
}

type System struct{}

// Exec replaces the current process with the selected AppImage. It deliberately
// does not invoke a shell or detach a child process.
func (System) Exec(path string, arguments []string) error {
	if !filepath.IsAbs(path) {
		return fmt.Errorf("AppImage launch path must be absolute: %q", path)
	}
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("inspect AppImage before launch %q: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("AppImage launch path %q is not a regular file", path)
	}
	argv := make([]string, 1, len(arguments)+1)
	argv[0] = path
	argv = append(argv, arguments...)
	if err := syscall.Exec(path, argv, os.Environ()); err != nil {
		return fmt.Errorf("execute AppImage %q: %w", path, err)
	}
	return errors.New("exec unexpectedly returned without replacing the process")
}

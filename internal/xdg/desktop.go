package xdg

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// ResolveDesktop chooses the user's Desktop directory without evaluating
// user-dirs.dirs as shell code. Missing or unusable configuration falls back
// to $HOME/Desktop and is reported as a warning.
func ResolveDesktop(paths Paths) (string, []string) {
	if executable, err := exec.LookPath("xdg-user-dir"); err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		output, err := exec.CommandContext(ctx, executable, "DESKTOP").Output()
		if err == nil {
			value := strings.TrimSpace(string(output))
			if filepath.IsAbs(value) {
				return filepath.Clean(value), nil
			}
			if value != "" {
				return filepath.Join(paths.Home, "Desktop"), []string{
					fmt.Sprintf("xdg-user-dir returned a non-absolute Desktop path %q; using %s", value, filepath.Join(paths.Home, "Desktop")),
				}
			}
		}
	}

	userDirs := filepath.Join(paths.ConfigHome, "user-dirs.dirs")
	if file, err := os.Open(userDirs); err == nil {
		value, parseErr := parseDesktopDirectory(file, paths.Home)
		closeErr := file.Close()
		if parseErr == nil && closeErr == nil && filepath.IsAbs(value) {
			return filepath.Clean(value), nil
		}
		if parseErr != nil {
			return filepath.Join(paths.Home, "Desktop"), []string{
				fmt.Sprintf("could not read Desktop directory from %s: %v; using %s", userDirs, parseErr, filepath.Join(paths.Home, "Desktop")),
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return filepath.Join(paths.Home, "Desktop"), []string{
			fmt.Sprintf("could not open %s: %v; using %s", userDirs, err, filepath.Join(paths.Home, "Desktop")),
		}
	}
	return filepath.Join(paths.Home, "Desktop"), []string{
		fmt.Sprintf("Desktop directory is not configured; using %s", filepath.Join(paths.Home, "Desktop")),
	}
}

func parseDesktopDirectory(file *os.File, home string) (string, error) {
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 4096), 1<<20)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok || strings.TrimSpace(key) != "XDG_DESKTOP_DIR" {
			continue
		}
		return parseUserDirValue(strings.TrimSpace(value), home)
	}
	if err := scanner.Err(); err != nil {
		return "", err
	}
	return "", errors.New("XDG_DESKTOP_DIR entry is absent")
}

func parseUserDirValue(value, home string) (string, error) {
	if value == "" {
		return "", errors.New("XDG_DESKTOP_DIR value is empty")
	}
	if value[0] == '\'' {
		return "", errors.New("XDG_DESKTOP_DIR uses unsupported single quotes")
	}
	if value[0] == '"' {
		if len(value) < 2 || value[len(value)-1] != '"' {
			return "", errors.New("XDG_DESKTOP_DIR has an unterminated quote")
		}
		value = value[1 : len(value)-1]
	}
	var result strings.Builder
	result.Grow(len(value))
	for index := 0; index < len(value); index++ {
		switch value[index] {
		case '\\':
			index++
			if index >= len(value) || (value[index] != '\\' && value[index] != '"') {
				return "", errors.New("XDG_DESKTOP_DIR contains an unsupported escape")
			}
			result.WriteByte(value[index])
		case '$':
			switch {
			case strings.HasPrefix(value[index:], "${HOME}"):
				result.WriteString(home)
				index += len("${HOME}") - 1
			case strings.HasPrefix(value[index:], "$HOME"):
				next := index + len("$HOME")
				if next < len(value) && isShellNameByte(value[next]) {
					return "", errors.New("XDG_DESKTOP_DIR contains an unsupported variable name")
				}
				result.WriteString(home)
				index += len("$HOME") - 1
			default:
				return "", errors.New("XDG_DESKTOP_DIR contains an unsupported variable expansion")
			}
		case '`':
			return "", errors.New("XDG_DESKTOP_DIR contains command substitution")
		default:
			result.WriteByte(value[index])
		}
	}
	resolved := result.String()
	if !filepath.IsAbs(resolved) {
		return "", fmt.Errorf("XDG_DESKTOP_DIR must resolve to an absolute path, got %q", resolved)
	}
	return filepath.Clean(resolved), nil
}

func isShellNameByte(value byte) bool {
	return value >= 'a' && value <= 'z' ||
		value >= 'A' && value <= 'Z' ||
		value >= '0' && value <= '9' || value == '_'
}

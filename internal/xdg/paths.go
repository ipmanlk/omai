package xdg

import (
	"fmt"
	"os"
	"path/filepath"
)

// Paths contains the resolved per-user XDG locations used by OMAI.
type Paths struct {
	Home       string
	DataHome   string
	ConfigHome string
	StateHome  string
}

// Resolve reads HOME and the XDG base-directory environment variables.
func Resolve() (Paths, []string, error) {
	return ResolveFrom(os.Getenv)
}

// ResolveFrom resolves XDG locations using getenv. Relative XDG overrides are
// rejected and reported, then replaced with their specification defaults.
func ResolveFrom(getenv func(string) string) (Paths, []string, error) {
	if getenv == nil {
		return Paths{}, nil, fmt.Errorf("resolve XDG paths: environment lookup is nil")
	}

	home := getenv("HOME")
	if home == "" {
		return Paths{}, nil, fmt.Errorf("resolve XDG paths: HOME is unset or empty")
	}
	if !filepath.IsAbs(home) {
		return Paths{}, nil, fmt.Errorf("resolve XDG paths: HOME must be absolute, got %q", home)
	}
	home = filepath.Clean(home)

	var warnings []string
	resolve := func(name, fallback string) string {
		value := getenv(name)
		if value == "" {
			return fallback
		}
		if !filepath.IsAbs(value) {
			warnings = append(warnings, fmt.Sprintf("%s must be absolute; using %s", name, fallback))
			return fallback
		}
		return filepath.Clean(value)
	}

	return Paths{
		Home:       home,
		DataHome:   resolve("XDG_DATA_HOME", filepath.Join(home, ".local", "share")),
		ConfigHome: resolve("XDG_CONFIG_HOME", filepath.Join(home, ".config")),
		StateHome:  resolve("XDG_STATE_HOME", filepath.Join(home, ".local", "state")),
	}, warnings, nil
}

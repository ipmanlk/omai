package xdg

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestResolveFromUsesXDGDefaults(t *testing.T) {
	paths, warnings, err := ResolveFrom(environment(map[string]string{
		"HOME": "/home/alice",
	}))
	if err != nil {
		t.Fatalf("ResolveFrom() error = %v", err)
	}

	want := Paths{
		Home:       "/home/alice",
		DataHome:   "/home/alice/.local/share",
		ConfigHome: "/home/alice/.config",
		StateHome:  "/home/alice/.local/state",
	}
	if !reflect.DeepEqual(paths, want) {
		t.Errorf("ResolveFrom() paths = %#v, want %#v", paths, want)
	}
	if len(warnings) != 0 {
		t.Errorf("ResolveFrom() warnings = %v, want none", warnings)
	}
}

func TestResolveFromUsesAbsoluteXDGOverrides(t *testing.T) {
	paths, warnings, err := ResolveFrom(environment(map[string]string{
		"HOME":            "/home/alice",
		"XDG_DATA_HOME":   "/mnt/user-data",
		"XDG_CONFIG_HOME": "/mnt/user-config",
		"XDG_STATE_HOME":  "/mnt/user-state",
	}))
	if err != nil {
		t.Fatalf("ResolveFrom() error = %v", err)
	}

	want := Paths{
		Home:       "/home/alice",
		DataHome:   "/mnt/user-data",
		ConfigHome: "/mnt/user-config",
		StateHome:  "/mnt/user-state",
	}
	if !reflect.DeepEqual(paths, want) {
		t.Errorf("ResolveFrom() paths = %#v, want %#v", paths, want)
	}
	if len(warnings) != 0 {
		t.Errorf("ResolveFrom() warnings = %v, want none", warnings)
	}
}

func TestResolveFromPreservesSpacesInAbsolutePaths(t *testing.T) {
	paths, _, err := ResolveFrom(environment(map[string]string{
		"HOME":           "/home/alice work ",
		"XDG_DATA_HOME":  "/data/home with spaces ",
		"XDG_STATE_HOME": "/state/home with spaces",
	}))
	if err != nil {
		t.Fatalf("ResolveFrom() error = %v", err)
	}
	if paths.Home != "/home/alice work " || paths.DataHome != "/data/home with spaces " ||
		paths.StateHome != "/state/home with spaces" {
		t.Errorf("ResolveFrom() paths = %#v, want absolute paths preserved", paths)
	}
}

func TestParseDesktopDirectoryExpandsOnlyHomeWithoutExecutingShell(t *testing.T) {
	path := filepath.Join(t.TempDir(), "user-dirs.dirs")
	if err := os.WriteFile(path, []byte("# generated\nXDG_DESKTOP_DIR=\"${HOME}/Desktop Work\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	got, err := parseDesktopDirectory(file, "/home/alice")
	if err != nil {
		t.Fatalf("parseDesktopDirectory() error = %v", err)
	}
	if got != "/home/alice/Desktop Work" {
		t.Errorf("desktop directory = %q, want /home/alice/Desktop Work", got)
	}
}

func TestParseDesktopDirectoryRejectsCommandSubstitutionAndRelativePaths(t *testing.T) {
	for name, contents := range map[string]string{
		"command substitution": `XDG_DESKTOP_DIR="$(touch /tmp/omai-marker)"`,
		"relative path":        `XDG_DESKTOP_DIR="Desktop"`,
		"single quotes":        `XDG_DESKTOP_DIR='$HOME/Desktop'`,
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "user-dirs.dirs")
			if err := os.WriteFile(path, []byte(contents+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			file, err := os.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			if _, err := parseDesktopDirectory(file, "/home/alice"); err == nil {
				t.Fatal("parseDesktopDirectory() error = nil, want rejection")
			}
		})
	}
}

func TestResolveFromFallsBackFromRelativeXDGOverrides(t *testing.T) {
	paths, warnings, err := ResolveFrom(environment(map[string]string{
		"HOME":            "/home/alice",
		"XDG_DATA_HOME":   "relative-data",
		"XDG_CONFIG_HOME": "relative-config",
		"XDG_STATE_HOME":  "relative-state",
	}))
	if err != nil {
		t.Fatalf("ResolveFrom() error = %v", err)
	}
	if paths.DataHome != "/home/alice/.local/share" ||
		paths.ConfigHome != "/home/alice/.config" ||
		paths.StateHome != "/home/alice/.local/state" {
		t.Errorf("ResolveFrom() paths = %#v, want XDG defaults", paths)
	}
	if len(warnings) != 3 {
		t.Fatalf("ResolveFrom() warnings = %v, want one warning per invalid override", warnings)
	}
}

func TestResolveFromRequiresAbsoluteHome(t *testing.T) {
	for _, home := range []string{"", "relative-home"} {
		t.Run(home, func(t *testing.T) {
			_, _, err := ResolveFrom(environment(map[string]string{"HOME": home}))
			if err == nil {
				t.Fatal("ResolveFrom() error = nil, want an error")
			}
		})
	}
}

func environment(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

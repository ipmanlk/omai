package manifest

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestValidateAcceptsInheritedLauncherPreferences(t *testing.T) {
	value := validManifest()
	if err := value.Validate(); err != nil {
		t.Fatalf("Validate() error = %v", err)
	}
}

func TestSharedTokenValidation(t *testing.T) {
	for name, test := range map[string]struct {
		value string
		key   bool
		cat   bool
	}{
		"word":       {value: "Utility", key: true, cat: true},
		"with dash":  {value: "game-engine", key: true, cat: true},
		"with dot":   {value: "org.example"},
		"with space": {value: "Two Words"},
		"empty":      {value: ""},
		"too long":   {value: strings.Repeat("a", 65), key: true},
		"path token": {value: "../escape"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := ValidDesktopKey(test.value); got != test.key {
				t.Errorf("ValidDesktopKey(%q) = %t, want %t", test.value, got, test.key)
			}
			if got := ValidCategory(test.value); got != test.cat {
				t.Errorf("ValidCategory(%q) = %t, want %t", test.value, got, test.cat)
			}
		})
	}
}

func TestSanitizeCategoriesFiltersAndDeduplicates(t *testing.T) {
	got := SanitizeCategories([]string{"Utility", "bad category", "Utility", "", strings.Repeat("x", 65), "Development"})
	want := []string{"Utility", "Development"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("SanitizeCategories() = %#v, want %#v", got, want)
	}
}

func TestValidateRejectsUnsafeIDsAndCommandNames(t *testing.T) {
	tests := map[string]func(*Manifest){
		"id traversal":         func(value *Manifest) { value.ID = "../escape" },
		"command path":         func(value *Manifest) { value.CommandName = "bin/editor" },
		"uppercase command":    func(value *Manifest) { value.CommandName = "Editor" },
		"invalid digest":       func(value *Manifest) { value.SHA256 = "not-a-digest" },
		"display name newline": func(value *Manifest) { value.DisplayName = "Editor\nInjected=1" },
		"comment control":      func(value *Manifest) { value.Comment = "bad\x1bcomment" },
		"version control": func(value *Manifest) {
			version := "1.0\nInjected=1"
			value.Version = &version
		},
		"oversized display name": func(value *Manifest) { value.DisplayName = strings.Repeat("a", 513) },
	}
	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			value := validManifest()
			mutate(&value)
			if err := value.Validate(); err == nil {
				t.Fatal("Validate() error = nil, want validation error")
			}
		})
	}
}

func validManifest() Manifest {
	return Manifest{
		SchemaVersion:  1,
		ID:             "org.example.Editor",
		DisplayName:    "Editor",
		CommandName:    "editor",
		SHA256:         "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		InstalledAt:    time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC),
		IdentitySource: IdentityAppStream,
		DesktopEntry:   "omai-org.example.Editor.desktop",
	}
}

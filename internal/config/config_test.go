package config

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestDefaults(t *testing.T) {
	want := Config{
		SchemaVersion: 1,
		Install:       InstallSettings{Mode: "move"},
		Desktop: DesktopSettings{
			MenuEntry:             true,
			DesktopShortcut:       true,
			RespectAppImageOptOut: true,
		},
	}
	if got := Defaults(); !reflect.DeepEqual(got, want) {
		t.Errorf("Defaults() = %#v, want %#v", got, want)
	}
}

func TestLoadMissingConfigUsesDefaults(t *testing.T) {
	got, err := Load(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if !reflect.DeepEqual(got, Defaults()) {
		t.Errorf("Load() = %#v, want defaults %#v", got, Defaults())
	}
}

func TestLoadAppliesPartialConfigOverDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"schemaVersion":1,"install":{"mode":"copy"}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	want := Defaults()
	want.Install.Mode = "copy"
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Load() = %#v, want %#v", got, want)
	}
}

func TestLoadRejectsUnsupportedSchemaAndUnknownFields(t *testing.T) {
	for name, contents := range map[string]string{
		"schema":  `{"schemaVersion":2}`,
		"unknown": `{"schemaVersion":1,"unexpected":true}`,
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.json")
			if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := Load(path); err == nil {
				t.Fatal("Load() error = nil, want validation error")
			}
		})
	}
}

func TestSaveRoundTripsWithPrivatePermissions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "omai", "config.json")
	config := Defaults()
	config.Install.Mode = "copy"

	if err := Save(path, config); err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if !reflect.DeepEqual(got, config) {
		t.Errorf("Load() = %#v, want %#v", got, config)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if gotMode := info.Mode().Perm(); gotMode != 0o600 {
		t.Errorf("config mode = %#o, want 0600", gotMode)
	}
}

func TestSetValidatesKnownSettings(t *testing.T) {
	config := Defaults()
	if err := Set(&config, "install.mode", "copy"); err != nil {
		t.Fatalf("Set() valid value error = %v", err)
	}
	if config.Install.Mode != "copy" {
		t.Errorf("install mode = %q, want copy", config.Install.Mode)
	}
	if err := Set(&config, "desktop.menuEntry", "not-a-bool"); err == nil {
		t.Fatal("Set() error = nil, want invalid boolean error")
	}
	if err := Set(&config, "unknown.key", "value"); err == nil {
		t.Fatal("Set() error = nil, want unknown-setting error")
	}
}

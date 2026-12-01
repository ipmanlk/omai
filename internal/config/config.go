package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"omai/internal/jsonutil"
)

const schemaVersion = 1

// Config holds OMAI's global user settings.
type Config struct {
	SchemaVersion int             `json:"schemaVersion"`
	Install       InstallSettings `json:"install"`
	Desktop       DesktopSettings `json:"desktop"`
}

type InstallSettings struct {
	Mode string `json:"mode"`
}

type DesktopSettings struct {
	MenuEntry             bool `json:"menuEntry"`
	DesktopShortcut       bool `json:"desktopShortcut"`
	RespectAppImageOptOut bool `json:"respectAppImageOptOut"`
}

type configFile struct {
	SchemaVersion *int         `json:"schemaVersion"`
	Install       *installFile `json:"install"`
	Desktop       *desktopFile `json:"desktop"`
}

type installFile struct {
	Mode *string `json:"mode"`
}

type desktopFile struct {
	MenuEntry             *bool `json:"menuEntry"`
	DesktopShortcut       *bool `json:"desktopShortcut"`
	RespectAppImageOptOut *bool `json:"respectAppImageOptOut"`
}

// Defaults returns the complete default configuration.
func Defaults() Config {
	return Config{
		SchemaVersion: schemaVersion,
		Install:       InstallSettings{Mode: "move"},
		Desktop: DesktopSettings{
			MenuEntry:             true,
			DesktopShortcut:       true,
			RespectAppImageOptOut: true,
		},
	}
}

// Load returns defaults when path does not exist and overlays a valid partial
// JSON document on those defaults.
func Load(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return Defaults(), nil
	}
	if err != nil {
		return Config{}, fmt.Errorf("read config %q: %w", path, err)
	}

	var file configFile
	if err := jsonutil.DecodeStrict(data, &file, fmt.Sprintf("config %q", path)); err != nil {
		return Config{}, err
	}
	if file.SchemaVersion == nil {
		return Config{}, fmt.Errorf("parse config %q: schemaVersion is required", path)
	}
	if *file.SchemaVersion != schemaVersion {
		return Config{}, fmt.Errorf("config %q uses unsupported schema version %d (supported: %d)", path, *file.SchemaVersion, schemaVersion)
	}

	config := Defaults()
	if file.Install != nil && file.Install.Mode != nil {
		config.Install.Mode = *file.Install.Mode
	}
	if file.Desktop != nil {
		if file.Desktop.MenuEntry != nil {
			config.Desktop.MenuEntry = *file.Desktop.MenuEntry
		}
		if file.Desktop.DesktopShortcut != nil {
			config.Desktop.DesktopShortcut = *file.Desktop.DesktopShortcut
		}
		if file.Desktop.RespectAppImageOptOut != nil {
			config.Desktop.RespectAppImageOptOut = *file.Desktop.RespectAppImageOptOut
		}
	}
	if err := config.Validate(); err != nil {
		return Config{}, fmt.Errorf("validate config %q: %w", path, err)
	}
	return config, nil
}

// Validate checks that config can be used by this OMAI version.
func (config Config) Validate() error {
	if config.SchemaVersion != schemaVersion {
		return fmt.Errorf("unsupported schema version %d (supported: %d)", config.SchemaVersion, schemaVersion)
	}
	if config.Install.Mode != "move" && config.Install.Mode != "copy" {
		return fmt.Errorf("install.mode must be move or copy")
	}
	return nil
}

// Save atomically writes config with mode 0600.
func Save(path string, config Config) error {
	if err := config.Validate(); err != nil {
		return fmt.Errorf("save config: %w", err)
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create config directory %q: %w", dir, err)
	}

	data, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return fmt.Errorf("encode config: %w", err)
	}
	data = append(data, '\n')

	temp, err := os.CreateTemp(dir, ".config-*.tmp")
	if err != nil {
		return fmt.Errorf("create temporary config in %q: %w", dir, err)
	}
	tempPath := temp.Name()
	defer os.Remove(tempPath)

	if err := temp.Chmod(0o600); err != nil {
		temp.Close()
		return fmt.Errorf("set config permissions: %w", err)
	}
	if _, err := temp.Write(data); err != nil {
		temp.Close()
		return fmt.Errorf("write config: %w", err)
	}
	if err := temp.Sync(); err != nil {
		temp.Close()
		return fmt.Errorf("sync config: %w", err)
	}
	if err := temp.Close(); err != nil {
		return fmt.Errorf("close config: %w", err)
	}
	if err := os.Rename(tempPath, path); err != nil {
		return fmt.Errorf("replace config %q: %w", path, err)
	}
	if dirHandle, err := os.Open(dir); err == nil {
		_ = dirHandle.Sync()
		_ = dirHandle.Close()
	}
	return nil
}

// Init creates a default config only when path does not already exist.
func Init(path string) (bool, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return false, fmt.Errorf("create config directory %q: %w", dir, err)
	}
	data, err := json.MarshalIndent(Defaults(), "", "  ")
	if err != nil {
		return false, fmt.Errorf("encode default config: %w", err)
	}
	data = append(data, '\n')

	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, os.ErrExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("create config %q: %w", path, err)
	}
	created := true
	defer func() {
		if created {
			_ = os.Remove(path)
		}
	}()
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return false, fmt.Errorf("write config %q: %w", path, err)
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return false, fmt.Errorf("sync config %q: %w", path, err)
	}
	if err := file.Close(); err != nil {
		return false, fmt.Errorf("close config %q: %w", path, err)
	}
	created = false
	return true, nil
}

// Set updates one supported global setting from its CLI string value.
func Set(config *Config, key, value string) error {
	if config == nil {
		return fmt.Errorf("set config: config is nil")
	}
	switch key {
	case "install.mode":
		if value != "move" && value != "copy" {
			return fmt.Errorf("install.mode must be move or copy")
		}
		config.Install.Mode = value
	case "desktop.menuEntry":
		parsed, err := parseBool(key, value)
		if err != nil {
			return err
		}
		config.Desktop.MenuEntry = parsed
	case "desktop.desktopShortcut":
		parsed, err := parseBool(key, value)
		if err != nil {
			return err
		}
		config.Desktop.DesktopShortcut = parsed
	case "desktop.respectAppImageOptOut":
		parsed, err := parseBool(key, value)
		if err != nil {
			return err
		}
		config.Desktop.RespectAppImageOptOut = parsed
	default:
		return fmt.Errorf("unknown config setting %q", key)
	}
	return nil
}

func parseBool(key, value string) (bool, error) {
	switch value {
	case "true":
		return true, nil
	case "false":
		return false, nil
	default:
		return false, fmt.Errorf("%s must be true or false", key)
	}
}

package manifest

import (
	"encoding/hex"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"
)

const SchemaVersion = 1

type IdentitySource string

const (
	IdentityUser      IdentitySource = "user"
	IdentityAppStream IdentitySource = "appstream"
	IdentityXAppImage IdentitySource = "xappimage"
	IdentityDesktop   IdentitySource = "desktop"
	IdentityGenerated IdentitySource = "generated"
)

var (
	appIDPattern       = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
	commandNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
	iconNamePattern    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
	asciiDashPattern   = regexp.MustCompile(`^[A-Za-z0-9-]+$`)
	categoryPattern    = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)
)

// ValidDesktopKey reports whether value is a safe desktop-entry key or
// category token. It is shared by metadata extraction and launcher rendering
// so a change to the allowed character set cannot make them disagree.
func ValidDesktopKey(value string) bool {
	return asciiDashPattern.MatchString(value)
}

// ValidCategory reports whether value is a bounded desktop category token.
func ValidCategory(value string) bool {
	return categoryPattern.MatchString(value)
}

// SanitizeCategories filters out invalid and duplicate category tokens while
// preserving the order of the first occurrence of each valid token.
func SanitizeCategories(values []string) []string {
	result := make([]string, 0, len(values))
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		if !ValidCategory(value) {
			continue
		}
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	return result
}

// Manifest is the authoritative per-app record stored under .metadata.
type Manifest struct {
	SchemaVersion       int            `json:"schemaVersion"`
	ID                  string         `json:"id"`
	DisplayName         string         `json:"displayName"`
	Comment             string         `json:"comment,omitempty"`
	CommandName         string         `json:"commandName"`
	SHA256              string         `json:"sha256"`
	InstalledAt         time.Time      `json:"installedAt"`
	IdentitySource      IdentitySource `json:"identitySource"`
	DesktopEntry        string         `json:"desktopEntry"`
	IconName            string         `json:"iconName,omitempty"`
	IconSHA256          string         `json:"iconSha256,omitempty"`
	Categories          []string       `json:"categories,omitempty"`
	IntegrationOptOut   bool           `json:"integrationOptOut,omitempty"`
	IntegrationOverride bool           `json:"integrationOverride,omitempty"`
	MenuEntry           *bool          `json:"menuEntry"`
	DesktopShortcut     *bool          `json:"desktopShortcut"`
	Architecture        string         `json:"architecture,omitempty"`
	Version             *string        `json:"version"`
}

// Validate rejects manifest values that could escape OMAI-owned paths or
// produce invalid command and desktop-entry names.
func (value Manifest) Validate() error {
	if value.SchemaVersion != SchemaVersion {
		return fmt.Errorf("unsupported manifest schema version %d (supported: %d)", value.SchemaVersion, SchemaVersion)
	}
	if !ValidAppID(value.ID) {
		return fmt.Errorf("invalid app ID %q", value.ID)
	}
	if strings.TrimSpace(value.DisplayName) == "" {
		return fmt.Errorf("display name must not be empty")
	}
	if !commandNamePattern.MatchString(value.CommandName) {
		return fmt.Errorf("invalid command name %q", value.CommandName)
	}
	if len(value.SHA256) != 64 {
		return fmt.Errorf("sha256 must contain 64 lowercase hexadecimal characters")
	}
	if _, err := hex.DecodeString(value.SHA256); err != nil || strings.ToLower(value.SHA256) != value.SHA256 {
		return fmt.Errorf("sha256 must contain 64 lowercase hexadecimal characters")
	}
	if value.InstalledAt.IsZero() {
		return fmt.Errorf("installedAt must be set")
	}
	switch value.IdentitySource {
	case IdentityUser, IdentityAppStream, IdentityXAppImage, IdentityDesktop, IdentityGenerated:
	default:
		return fmt.Errorf("invalid identity source %q", value.IdentitySource)
	}
	if filepath.Base(value.DesktopEntry) != value.DesktopEntry ||
		!strings.HasPrefix(value.DesktopEntry, "omai-") ||
		!strings.HasSuffix(value.DesktopEntry, ".desktop") {
		return fmt.Errorf("invalid OMAI desktop-entry filename %q", value.DesktopEntry)
	}
	if value.IconName != "" && !ValidIconName(value.IconName) {
		return fmt.Errorf("invalid icon name %q", value.IconName)
	}
	if value.IconSHA256 != "" {
		if len(value.IconSHA256) != 64 {
			return fmt.Errorf("icon sha256 must contain 64 lowercase hexadecimal characters")
		}
		if _, err := hex.DecodeString(value.IconSHA256); err != nil || strings.ToLower(value.IconSHA256) != value.IconSHA256 {
			return fmt.Errorf("icon sha256 must contain 64 lowercase hexadecimal characters")
		}
	}
	if value.Version != nil && strings.TrimSpace(*value.Version) == "" {
		return fmt.Errorf("version must be omitted when unknown")
	}
	if !validPresentationText(value.DisplayName, 512) {
		return fmt.Errorf("display name is too long or contains a control character")
	}
	if !validPresentationText(value.Comment, 512) {
		return fmt.Errorf("comment is too long or contains a control character")
	}
	if value.Version != nil && !validPresentationText(*value.Version, 256) {
		return fmt.Errorf("version is too long or contains a control character")
	}
	if value.DesktopEntry != "omai-"+value.ID+".desktop" {
		return fmt.Errorf("desktop-entry filename does not match app ID %q", value.ID)
	}
	for _, category := range value.Categories {
		if !ValidCategory(category) {
			return fmt.Errorf("invalid desktop category %q", category)
		}
	}
	return nil
}

func ValidAppID(value string) bool {
	return value != "." && value != ".." && appIDPattern.MatchString(value)
}

func ValidCommandName(value string) bool {
	return commandNamePattern.MatchString(value)
}

func ValidIconName(value string) bool {
	return iconNamePattern.MatchString(value)
}

func validPresentationText(value string, maxBytes int) bool {
	if len(value) > maxBytes {
		return false
	}
	for _, character := range value {
		if unicode.IsControl(character) && character != '\t' {
			return false
		}
	}
	return true
}

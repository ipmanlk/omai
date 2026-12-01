package desktop

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"omai/internal/manifest"
)

const genericIcon = "application-x-executable"

// Entry is the safe, OMAI-owned subset used to generate a launchable desktop
// entry. Upstream Exec and action fields are intentionally not represented.
type Entry struct {
	ID           string
	DisplayName  string
	Comment      string
	Categories   []string
	CommandPath  string
	AppImageName string
	Version      string
	Architecture string
	IconName     string
	Terminal     bool
}

func RenderEntry(value Entry) ([]byte, error) {
	if !manifest.ValidAppID(value.ID) {
		return nil, fmt.Errorf("invalid app ID %q", value.ID)
	}
	if strings.TrimSpace(value.DisplayName) == "" {
		return nil, errors.New("desktop entry display name must not be empty")
	}
	if !filepath.IsAbs(value.CommandPath) || strings.ContainsAny(value.CommandPath, "\x00\r\n") {
		return nil, fmt.Errorf("managed AppImage path must be absolute and contain no line breaks")
	}
	iconName := value.IconName
	if !manifest.ValidIconName(iconName) {
		iconName = genericIcon
	}
	execValue, err := EscapeExecArgument(value.CommandPath)
	if err != nil {
		return nil, err
	}

	var output strings.Builder
	output.WriteString("[Desktop Entry]\n")
	output.WriteString("Type=Application\n")
	fmt.Fprintf(&output, "Name=%s\n", escapeDesktopValue(value.DisplayName))
	if value.Comment != "" {
		fmt.Fprintf(&output, "Comment=%s\n", escapeDesktopValue(value.Comment))
	}
	fmt.Fprintf(&output, "Exec=%s\n", execValue)
	fmt.Fprintf(&output, "TryExec=%s\n", escapeDesktopValue(value.CommandPath))
	fmt.Fprintf(&output, "Icon=%s\n", iconName)
	fmt.Fprintf(&output, "Terminal=%t\n", value.Terminal)
	categories := safeCategories(value.Categories)
	if len(categories) == 0 {
		categories = []string{"Utility"}
	}
	fmt.Fprintf(&output, "Categories=%s;\n", strings.Join(categories, ";"))
	output.WriteString("X-OMAI-Managed=true\n")
	fmt.Fprintf(&output, "X-OMAI-AppID=%s\n", value.ID)
	if value.AppImageName != "" {
		fmt.Fprintf(&output, "X-AppImage-Name=%s\n", escapeDesktopValue(value.AppImageName))
	}
	if value.Version != "" {
		fmt.Fprintf(&output, "X-AppImage-Version=%s\n", escapeDesktopValue(value.Version))
	}
	if value.Architecture != "" {
		fmt.Fprintf(&output, "X-AppImage-Arch=%s\n", escapeDesktopValue(value.Architecture))
	}
	return []byte(output.String()), nil
}

// EscapeExecArgument quotes a single desktop-entry Exec argument. It does not
// invoke a shell and doubles field-code percent signs.
func EscapeExecArgument(value string) (string, error) {
	if strings.ContainsAny(value, "\x00\r\n") {
		return "", errors.New("exec argument contains a forbidden control character")
	}
	var output strings.Builder
	output.WriteByte('"')
	for _, character := range value {
		switch character {
		case '\\':
			// The Exec quoting rule adds one backslash, then the desktop
			// entry string rule doubles each backslash again.
			output.WriteString("\\\\\\\\")
		case '"', '$', '`':
			output.WriteString("\\\\")
			output.WriteRune(character)
		case '%':
			output.WriteString("%%")
		default:
			output.WriteRune(character)
		}
	}
	output.WriteByte('"')
	return output.String(), nil
}

func escapeDesktopValue(value string) string {
	var output strings.Builder
	for _, character := range value {
		switch character {
		case '\\':
			output.WriteString("\\\\")
		case '\n':
			output.WriteString("\\n")
		case '\t':
			output.WriteString("\\t")
		case '\r':
			output.WriteString("\\r")
		case '\x00':
			// Invalid NUL bytes are dropped from presentation metadata.
		default:
			output.WriteRune(character)
		}
	}
	return output.String()
}

func safeCategories(categories []string) []string {
	return manifest.SanitizeCategories(categories)
}

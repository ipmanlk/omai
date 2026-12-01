package shellinit

import (
	"fmt"
	"path/filepath"
	"strings"
)

// Render returns an idempotent shell snippet that adds the managed AppImage
// directory to PATH. It never edits shell startup files.
func Render(shell, managedDir string) (string, error) {
	if !filepath.IsAbs(managedDir) || strings.ContainsRune(managedDir, '\x00') {
		return "", fmt.Errorf("managed AppImage directory must be an absolute path")
	}
	managedDir = filepath.Clean(managedDir)
	switch shell {
	case "bash", "zsh":
		quoted := singleQuote(managedDir)
		return "OMAI_APPIMAGE_DIR=" + quoted + "\n" +
			"case \":${PATH}:\" in\n" +
			"  *\":${OMAI_APPIMAGE_DIR}:\"*) ;;\n" +
			"  *) export PATH=\"${OMAI_APPIMAGE_DIR}${PATH:+:${PATH}}\" ;;\n" +
			"esac\n" +
			"unset OMAI_APPIMAGE_DIR\n", nil
	case "fish":
		quoted := fishQuote(managedDir)
		return "set -l omai_appimage_dir " + quoted + "\n" +
			"if not contains -- $omai_appimage_dir $PATH\n" +
			"    set -gx PATH $omai_appimage_dir $PATH\n" +
			"end\n", nil
	default:
		return "", fmt.Errorf("unsupported shell %q; supported shells are bash, zsh, and fish", shell)
	}
}

func singleQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}

func fishQuote(value string) string {
	var output strings.Builder
	output.WriteByte('\'')
	for _, character := range value {
		if character == '\\' || character == '\'' {
			output.WriteByte('\\')
		}
		output.WriteRune(character)
	}
	output.WriteByte('\'')
	return output.String()
}

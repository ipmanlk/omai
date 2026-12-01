package desktop

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestRenderEntryEscapesPresentationAndExecValues(t *testing.T) {
	entry := Entry{
		ID:           "org.example.Editor",
		DisplayName:  "Editor \"Pro\" \\\nTools",
		Comment:      "A $500 tool\tfor O'Malley",
		Categories:   []string{"Development", "Utility", "Bad Category", "Development"},
		CommandPath:  `/home/alice work/Editor%` + "`$x\\path",
		AppImageName: "org.example.Editor",
		Version:      "1.2.3",
		Architecture: "x86_64",
		IconName:     "omai-org.example.Editor",
		Terminal:     true,
	}
	data, err := RenderEntry(entry)
	if err != nil {
		t.Fatalf("RenderEntry() error = %v", err)
	}
	text := string(data)
	// Raw-string fragments make the exact byte counts unambiguous; building
	// them from the renderer's escaping rules would hide a shared mistake.
	expectedName := `Name=Editor "Pro" \\\nTools` + "\n"
	expectedExec := `Exec="/home/alice work/Editor%%\\` + "`" + `\\$x\\\\path"`
	for _, expected := range []string{
		expectedName,
		"Comment=A $500 tool\\tfor O'Malley\n",
		expectedExec,
		"TryExec=/home/alice work/Editor%`$x\\\\path\n",
		"Icon=omai-org.example.Editor\n",
		"Terminal=true\n",
		"Categories=Development;Utility;\n",
		"X-OMAI-Managed=true\n",
		"X-OMAI-AppID=org.example.Editor\n",
		"X-AppImage-Version=1.2.3\n",
		"X-AppImage-Arch=x86_64\n",
	} {
		if !strings.Contains(text, expected) {
			t.Errorf("rendered entry missing %q:\n%s", expected, text)
		}
	}
	if strings.Contains(text, "Exec=touch") || strings.Contains(text, "Actions=") {
		t.Errorf("renderer copied untrusted launch fields:\n%s", text)
	}
}

func TestRenderedEntryPassesDesktopFileValidator(t *testing.T) {
	validator, err := exec.LookPath("desktop-file-validate")
	if err != nil {
		t.Skip("desktop-file-validate is not installed")
	}
	entry, err := RenderEntry(Entry{
		ID:          "org.example.Special",
		DisplayName: "Special",
		CommandPath: "/tmp/omai $data/`dir`/\"quote\"/back\\slash%dir/app",
	})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "omai-special.desktop")
	if err := os.WriteFile(path, entry, 0o600); err != nil {
		t.Fatal(err)
	}
	output, err := exec.Command(validator, path).CombinedOutput()
	if err != nil {
		t.Fatalf("desktop-file-validate rejected the rendered entry: %v\n%s\n%s", err, output, entry)
	}
}

func TestRenderEntryUsesGenericIconAndDefaultCategory(t *testing.T) {
	data, err := RenderEntry(Entry{
		ID:          "org.example.App",
		DisplayName: "Example",
		CommandPath: "/home/alice/appimages/example",
		IconName:    "../../outside",
		Categories:  []string{"Bad Category"},
	})
	if err != nil {
		t.Fatalf("RenderEntry() error = %v", err)
	}
	text := string(data)
	if !strings.Contains(text, "Icon=application-x-executable\n") {
		t.Errorf("generic icon missing:\n%s", text)
	}
	if !strings.Contains(text, "Categories=Utility;\n") {
		t.Errorf("default category missing:\n%s", text)
	}
}

func TestEscapeExecArgumentRejectsControlCharacters(t *testing.T) {
	for _, value := range []string{"/tmp/a\nb", "/tmp/a\x00b"} {
		if _, err := EscapeExecArgument(value); err == nil {
			t.Errorf("EscapeExecArgument(%q) error = nil, want error", value)
		}
	}
}

func TestEscapeExecArgumentQuotesEmbeddedQuotes(t *testing.T) {
	got, err := EscapeExecArgument(`/tmp/it's "quoted"`)
	if err != nil {
		t.Fatalf("EscapeExecArgument() error = %v", err)
	}
	if got != "\"/tmp/it's \\\\\"quoted\\\\\"\"" {
		t.Errorf("escaped argument = %q, want quoted and escaped argument", got)
	}
}

package shellinit

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestRenderedSnippetsPrependOnce asserts the actual behavior users rely on:
// after sourcing the snippet twice, the managed directory appears exactly once
// at the front of PATH. Substring checks on the generated text cannot detect a
// broken snippet that never changes PATH or duplicates it.
func TestRenderedSnippetsPrependOnce(t *testing.T) {
	dir := t.TempDir()
	managed := filepath.Join(dir, "O'Malley apps")
	for _, shell := range []string{"bash", "zsh", "fish"} {
		t.Run(shell, func(t *testing.T) {
			interpreter, err := exec.LookPath(shell)
			if err != nil {
				t.Skipf("%s is not installed: %v", shell, err)
			}
			snippet, err := Render(shell, managed)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(snippet, ".bashrc") || strings.Contains(snippet, ".zshrc") ||
				strings.Contains(snippet, "config.fish") {
				t.Fatalf("snippet edits a shell startup file:\n%s", snippet)
			}

			var script, want string
			switch shell {
			case "fish":
				script = "set -gx PATH /usr/bin /bin\n" + snippet + "\n" + snippet +
					"\nprintf '%s' (string join ':' $PATH)\n"
				want = managed + ":/usr/bin:/bin"
			default:
				script = "PATH=/usr/bin:/bin\n" + snippet + "\n" + snippet +
					"\nprintf '%s' \"$PATH\"\n"
				want = managed + ":/usr/bin:/bin"
			}
			output, err := exec.Command(interpreter, "-c", script).CombinedOutput()
			if err != nil {
				t.Fatalf("sourcing %s snippet failed: %v\n%s\nsnippet:\n%s", shell, err, output, snippet)
			}
			if got := strings.TrimSpace(string(output)); got != want {
				t.Errorf("PATH after sourcing %s twice = %q, want %q", shell, got, want)
			}
		})
	}
}

func TestRenderRejectsUnsupportedShellAndRelativeDirectory(t *testing.T) {
	tests := []struct {
		name  string
		shell string
		dir   string
	}{
		{name: "unsupported shell", shell: "tcsh", dir: "/home/user/appimages"},
		{name: "relative directory", shell: "bash", dir: "appimages"},
		{name: "empty directory", shell: "bash", dir: ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := Render(test.shell, test.dir); err == nil {
				t.Fatalf("Render(%q, %q) error = nil, want rejection", test.shell, test.dir)
			}
		})
	}
}

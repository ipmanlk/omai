package cli

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"omai/internal/config"
	"omai/internal/manager"
)

func TestParseInstallArgsAndReplacementOptions(t *testing.T) {
	options, source, err := parseInstallArgs([]string{
		"--copy", "--replace", "--id", "org.example.Editor",
		"--command", "editor", "--no-menu-entry", "--desktop-shortcut",
		"--force-integration", "--", "-Editor.AppImage",
	})
	if err != nil {
		t.Fatalf("parseInstallArgs() error = %v", err)
	}
	if source != "-Editor.AppImage" {
		t.Errorf("source = %q, want path after --", source)
	}
	if options.Copy == nil || !*options.Copy || !options.Replace ||
		options.ID != "org.example.Editor" || options.CommandName != "editor" ||
		options.MenuEntry == nil || *options.MenuEntry ||
		options.DesktopShortcut == nil || !*options.DesktopShortcut ||
		!options.ForceIntegration {
		t.Errorf("parsed install options = %#v", options)
	}
}

func TestParseOpenActionsRejectInvalidCombinations(t *testing.T) {
	for _, args := range [][]string{
		{"--run-once", "--install-and-run", "Editor.AppImage"},
		{"--run-once", "--copy", "Editor.AppImage"},
		{"--replace", "Editor.AppImage"},
		{"--install-and-run", "one.AppImage", "two.AppImage"},
	} {
		t.Run(strings.Join(args, "_"), func(t *testing.T) {
			if _, _, _, err := parseOpenArgs(args); err == nil {
				t.Fatalf("parseOpenArgs(%v) error = nil, want rejection", args)
			}
		})
	}
	action, options, source, err := parseOpenArgs([]string{"--install-and-run", "--replace", "Editor.AppImage"})
	if err != nil {
		t.Fatal(err)
	}
	if action != "install-and-run" || !options.Replace || source != "Editor.AppImage" {
		t.Errorf("parsed open action = %q, options = %#v, source = %q", action, options, source)
	}
}

func TestOpenPromptDefaultsToRunOnceAndEOFAlwaysCancels(t *testing.T) {
	appManager, err := manager.New(t.TempDir(), "", config.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	target := manager.OpenTarget{Path: "/tmp/Editor.AppImage", NeedsExecute: true}
	for _, test := range []struct {
		name  string
		input string
		want  string
	}{
		{name: "enter selects run once", input: "\n", want: "run-once"},
		{name: "explicit run once", input: "2\n", want: "run-once"},
		{name: "install and run", input: "1\n", want: "install-and-run"},
		{name: "cancel", input: "3\n", want: "cancel"},
		{name: "EOF cancels even with a partial selection", input: "1", want: "cancel"},
		{name: "empty EOF cancels", input: "", want: "cancel"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var output bytes.Buffer
			got, err := promptOpenAction(strings.NewReader(test.input), &output, target, manager.InstallOptions{}, appManager)
			if err != nil {
				t.Fatal(err)
			}
			if got != test.want {
				t.Errorf("promptOpenAction() = %q, want %q", got, test.want)
			}
			if !strings.Contains(output.String(), appManager.StoreRoot()) ||
				!strings.Contains(output.String(), "owner-execute") {
				t.Errorf("prompt did not describe import destination and permission change:\n%s", output.String())
			}
		})
	}
}

func TestConfirmationDefaultsToNo(t *testing.T) {
	for _, test := range []struct {
		name  string
		input string
		want  bool
	}{
		{name: "EOF", input: "", want: false},
		{name: "empty line", input: "\n", want: false},
		{name: "no", input: "no\n", want: false},
		{name: "yes abbreviation", input: "y\n", want: true},
		{name: "yes", input: "yes\n", want: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := confirm(strings.NewReader(test.input), &bytes.Buffer{}, "continue? ", false)
			if err != nil {
				t.Fatal(err)
			}
			if got != test.want {
				t.Errorf("confirm(%q) = %t, want %t", test.input, got, test.want)
			}
		})
	}
}

func TestIsInteractiveRejectsNullDevice(t *testing.T) {
	null, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer null.Close()
	if isInteractive(null, null) {
		t.Error("null device was detected as an interactive terminal")
	}
	if isInteractive(null, os.Stderr) {
		t.Error("non-terminal input was detected as interactive")
	}
}

func TestParseUpdateArgs(t *testing.T) {
	all, yes, jsonOutput, ids, err := parseUpdateArgs([]string{"--all", "--yes", "--json"})
	if err != nil {
		t.Fatal(err)
	}
	if !all || !yes || !jsonOutput || len(ids) != 0 {
		t.Errorf("parseUpdateArgs() = (%t, %t, %t, %v)", all, yes, jsonOutput, ids)
	}
	if _, _, _, _, err := parseUpdateArgs([]string{"--bad"}); err == nil {
		t.Fatal("parseUpdateArgs(--bad) error = nil")
	}
}

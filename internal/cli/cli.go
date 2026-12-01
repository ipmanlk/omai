package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"omai/internal/config"
	"omai/internal/xdg"
)

const (
	ExitSuccess = 0
	ExitFailure = 1
	ExitUsage   = 2
)

const usage = `Usage: omai <command> [arguments]

Commands:
  install FILE             Import an AppImage
  open FILE                Open an AppImage with an explicit first-open choice
  open-handler enable|disable
                            Configure the per-user file-manager handler
  list [--json]            List managed AppImages
  info NAME                Show managed-app details
  check-updates [NAME...]  Check supported update sources
  update NAME|--all        Apply an available update
  remove NAME              Remove a managed AppImage
  relink NAME FILE         Restore a missing managed payload
  repair [NAME]            Reconcile managed desktop integration
  rename NAME --command NAME
                            Change the shell command name
  init SHELL               Print a shell PATH snippet
  config init|show|set     Manage user configuration

App arguments accept a stable ID, command name, or display name. Close
misspellings are recognized and confirmed interactively.

Options:
  -h, --help               Show this help
  --version                Show version
`

// Run executes one CLI invocation and returns a stable process exit code.
// Help and version requests are handled before reading environment or files.
func Run(args []string, stdout, stderr io.Writer, version string) int {
	return RunWithInput(args, os.Stdin, stdout, stderr, version)
}

// RunWithInput executes one CLI invocation using stdin for command prompts.
func RunWithInput(args []string, stdin io.Reader, stdout, stderr io.Writer, version string) int {
	if stdout == nil || stderr == nil {
		return ExitFailure
	}
	if len(args) == 0 || isHelp(args[0]) || args[0] == "help" {
		_, _ = io.WriteString(stdout, usage)
		return ExitSuccess
	}
	if args[0] == "--version" || args[0] == "version" {
		if len(args) != 1 {
			return usageError(stderr, "version does not accept arguments")
		}
		_, _ = fmt.Fprintf(stdout, "omai %s\n", version)
		return ExitSuccess
	}

	if args[0] == "config" {
		return runConfig(args[1:], stdout, stderr)
	}

	if len(args) > 1 && (isHelp(args[1]) || args[1] == "help") {
		_, _ = fmt.Fprintf(stdout, "%s\n", commandUsage(args[0]))
		return ExitSuccess
	}
	if err := validateCommandSyntax(args); err != nil {
		return usageError(stderr, "%v", err)
	}
	interactive := isInteractive(stdin, stderr)
	if stdin == nil {
		stdin = strings.NewReader("")
	}
	return runCommand(args, stdin, stdout, stderr, interactive)
}

func runConfig(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || isHelp(args[0]) {
		_, _ = io.WriteString(stdout, "Usage: omai config init|show|set KEY VALUE\n")
		return ExitSuccess
	}
	switch args[0] {
	case "init", "show":
		if len(args) != 1 {
			return usageError(stderr, "usage: omai config %s", args[0])
		}
	case "set":
		if len(args) != 3 {
			return usageError(stderr, "usage: omai config set KEY VALUE")
		}
	default:
		return usageError(stderr, "unknown config command %q; use init, show, or set", args[0])
	}
	paths, warnings, err := xdg.Resolve()
	for _, warning := range warnings {
		_, _ = fmt.Fprintf(stderr, "warning: %s\n", warning)
	}
	if err != nil {
		return runtimeError(stderr, "%v", err)
	}
	configPath := filepath.Join(paths.ConfigHome, "omai", "config.json")

	switch args[0] {
	case "init":
		return runConfigInit(configPath, stdout, stderr)
	case "show":
		return runConfigShow(configPath, paths, stdout, stderr)
	default: // "set" is the only remaining validated command.
		return runConfigSet(configPath, args[1], args[2], paths, stdout, stderr)
	}
}

func runConfigInit(configPath string, stdout, stderr io.Writer) int {
	created, err := config.Init(configPath)
	if err != nil {
		return runtimeError(stderr, "%v", err)
	}
	if created {
		_, _ = fmt.Fprintf(stdout, "Created %s\n", configPath)
	} else {
		_, _ = fmt.Fprintf(stdout, "Config already exists; left unchanged: %s\n", configPath)
	}
	return ExitSuccess
}

func runConfigShow(configPath string, paths xdg.Paths, stdout, stderr io.Writer) int {
	value, err := config.Load(configPath)
	if err != nil {
		return runtimeError(stderr, "%v", err)
	}
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return runtimeError(stderr, "encode config: %v", err)
	}
	_, _ = fmt.Fprintf(stdout, "Config: %s\nData home: %s\nState home: %s\n\n%s\n",
		configPath, paths.DataHome, paths.StateHome, data)
	return ExitSuccess
}

func runConfigSet(configPath, key, valueText string, paths xdg.Paths, stdout, stderr io.Writer) int {
	value, err := config.Load(configPath)
	if err != nil {
		return runtimeError(stderr, "%v", err)
	}
	previous := value
	if err := config.Set(&value, key, valueText); err != nil {
		return usageError(stderr, "%v", err)
	}
	if err := config.Save(configPath, value); err != nil {
		return runtimeError(stderr, "%v", err)
	}
	_, _ = fmt.Fprintf(stdout, "Updated %s\n", key)
	if previous.Desktop != value.Desktop {
		if err := reconcileDesktopSettings(paths, value, stderr); err != nil {
			return runtimeError(stderr, "configuration saved, but desktop integration is incomplete: %v; run `omai repair` to retry", err)
		}
	}
	return ExitSuccess
}

func isHelp(argument string) bool {
	return argument == "-h" || argument == "--help"
}

func usageError(stderr io.Writer, format string, values ...any) int {
	_, _ = fmt.Fprintf(stderr, "error: %s\n", strings.TrimSpace(fmt.Sprintf(format, values...)))
	_, _ = io.WriteString(stderr, "Run `omai --help` for usage.\n")
	return ExitUsage
}

func runtimeError(stderr io.Writer, format string, values ...any) int {
	_, _ = fmt.Fprintf(stderr, "error: %s\n", fmt.Sprintf(format, values...))
	return ExitFailure
}

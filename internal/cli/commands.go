package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
	"omai/internal/appimage"
	"omai/internal/config"
	"omai/internal/desktop"
	"omai/internal/manager"
	"omai/internal/shellinit"
	"omai/internal/update"
	"omai/internal/xdg"
)

func commandUsage(command string) string {
	switch command {
	case "install":
		return "Usage: omai install [OPTIONS] FILE"
	case "open":
		return "Usage: omai open [--install-and-run|--run-once] [OPTIONS] FILE"
	case "list":
		return "Usage: omai list [--json]"
	case "info":
		return "Usage: omai info NAME"
	case "check-updates":
		return "Usage: omai check-updates [--json] [NAME...]"
	case "update":
		return "Usage: omai update [--yes] [--json] NAME | --all"
	case "remove":
		return "Usage: omai remove [--yes] NAME"
	case "relink":
		return "Usage: omai relink [--copy|--move] NAME FILE"
	case "repair":
		return "Usage: omai repair [NAME]"
	case "rename":
		return "Usage: omai rename NAME --command NEW_COMMAND"
	case "init":
		return "Usage: omai init bash|zsh|fish"
	case "open-handler":
		return "Usage: omai open-handler enable|disable"
	default:
		return usage
	}
}

func runCommand(args []string, stdin io.Reader, stdout, stderr io.Writer, interactive bool) int {
	if len(args) == 0 {
		return usageError(stderr, "missing command")
	}
	switch args[0] {
	case "init":
		return runInit(args[1:], stdout, stderr)
	case "open-handler":
		return runOpenHandler(args[1:], stdout, stderr)
	case "install", "open", "list", "info", "check-updates", "update",
		"remove", "relink", "repair", "rename":
	default:
		return usageError(stderr, "unknown command %q; run `omai --help` for usage", args[0])
	}

	paths, err := resolvePaths(stderr)
	if err != nil {
		return runtimeError(stderr, "%v", err)
	}
	settings, err := config.Load(filepath.Join(paths.ConfigHome, "omai", "config.json"))
	if err != nil {
		return runtimeError(stderr, "%v", err)
	}
	desktopDir, warnings := xdg.ResolveDesktop(paths)
	for _, warning := range warnings {
		_, _ = fmt.Fprintf(stderr, "warning: %s\n", warning)
	}
	appManager, err := manager.New(paths.DataHome, desktopDir, settings)
	if err != nil {
		return runtimeError(stderr, "%v", err)
	}
	switch args[0] {
	case "install":
		return runInstall(args[1:], appManager, stdin, stdout, stderr, interactive)
	case "open":
		return runOpen(args[1:], appManager, stdin, stdout, stderr, interactive)
	case "list":
		return runList(args[1:], appManager, stdout, stderr)
	case "info":
		return runInfo(args[1:], appManager, stdin, stdout, stderr, interactive)
	case "check-updates":
		return runCheckUpdates(args[1:], appManager, stdin, stdout, stderr, interactive)
	case "update":
		return runUpdate(args[1:], appManager, stdin, stdout, stderr, interactive)
	case "remove":
		return runRemove(args[1:], appManager, stdin, stdout, stderr, interactive)
	case "relink":
		return runRelink(args[1:], appManager, stdin, stdout, stderr, interactive)
	case "repair":
		return runRepair(args[1:], appManager, stdin, stdout, stderr, interactive)
	case "rename":
		return runRename(args[1:], appManager, stdin, stdout, stderr, interactive)
	default:
		return usageError(stderr, "unknown command %q; run `omai --help` for usage", args[0])
	}
}

func resolvePaths(stderr io.Writer) (xdg.Paths, error) {
	paths, warnings, err := xdg.Resolve()
	for _, warning := range warnings {
		_, _ = fmt.Fprintf(stderr, "warning: %s\n", warning)
	}
	if err != nil {
		return xdg.Paths{}, err
	}
	return paths, nil
}

func runInit(args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 {
		return usageError(stderr, "%s", commandUsage("init"))
	}
	paths, err := resolvePaths(stderr)
	if err != nil {
		return runtimeError(stderr, "%v", err)
	}
	snippet, err := shellinit.Render(args[0], filepath.Join(paths.DataHome, "appimages"))
	if err != nil {
		return usageError(stderr, "%v", err)
	}
	_, _ = io.WriteString(stdout, snippet)
	return ExitSuccess
}

func runOpenHandler(args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 || (args[0] != "enable" && args[0] != "disable") {
		return usageError(stderr, "%s", commandUsage("open-handler"))
	}
	paths, err := resolvePaths(stderr)
	if err != nil {
		return runtimeError(stderr, "%v", err)
	}
	var result desktop.HandlerResult
	if args[0] == "enable" {
		executable, execErr := os.Executable()
		if execErr != nil {
			return runtimeError(stderr, "resolve OMAI executable: %v", execErr)
		}
		result, err = desktop.EnableOpenHandler(paths.DataHome, paths.ConfigHome, paths.StateHome, executable)
	} else {
		result, err = desktop.DisableOpenHandler(paths.DataHome, paths.ConfigHome, paths.StateHome)
	}
	if err != nil {
		return runtimeError(stderr, "%v", err)
	}
	if len(result.MIMETypes) == 0 {
		_, _ = io.WriteString(stdout, "AppImage file-manager handler is already inactive.\n")
		return ExitSuccess
	}
	if args[0] == "enable" {
		_, _ = fmt.Fprintf(stdout, "Enabled the per-user terminal-backed handler for: %s\n", strings.Join(result.MIMETypes, ", "))
	} else {
		_, _ = fmt.Fprintf(stdout, "Disabled the per-user AppImage handler for: %s\n", strings.Join(result.MIMETypes, ", "))
	}
	return ExitSuccess
}

func runInstall(args []string, appManager *manager.Manager, stdin io.Reader, stdout, stderr io.Writer, interactive bool) int {
	options, source, err := parseInstallArgs(args)
	if err != nil {
		return usageError(stderr, "%v", err)
	}
	result, cancelled, err := installWithConsent(source, options, appManager, stdin, stderr, interactive)
	if err != nil {
		return runtimeError(stderr, "%v", err)
	}
	if cancelled {
		_, _ = io.WriteString(stdout, "Installation cancelled.\n")
		return ExitSuccess
	}
	printInstallResult(stdout, stderr, result, appManager)
	return ExitSuccess
}

func installWithConsent(
	source string,
	options manager.InstallOptions,
	appManager *manager.Manager,
	stdin io.Reader,
	stderr io.Writer,
	interactive bool,
) (manager.InstallResult, bool, error) {
	result, err := appManager.Install(source, options)
	if !errors.Is(err, manager.ErrReplacementRequired) || options.Replace {
		return result, false, err
	}
	if !interactive {
		return result, false, err
	}
	_, _ = io.WriteString(stderr, err.Error()+"\n")
	confirmed, promptErr := confirm(stdin, stderr, "Replace the existing app? [y/N] ", false)
	if promptErr != nil {
		return result, false, promptErr
	}
	if !confirmed {
		return manager.InstallResult{}, true, nil
	}
	options.Replace = true
	result, err = appManager.Install(source, options)
	return result, false, err
}

func printInstallResult(stdout, stderr io.Writer, result manager.InstallResult, appManager *manager.Manager) {
	verb := "Installed"
	if result.Duplicate {
		verb = "Already managed"
	}
	_, _ = fmt.Fprintf(stdout, "%s %s (%s)\nCommand: %s\nPath: %s\n",
		verb, result.Manifest.DisplayName, result.Manifest.ID, result.Manifest.CommandName, result.PayloadPath)
	if result.Manifest.Version != nil {
		_, _ = fmt.Fprintf(stdout, "Version: %s\n", *result.Manifest.Version)
	}
	if result.SourceRemoved {
		_, _ = io.WriteString(stdout, "Source: moved into the managed store\n")
	}
	if result.ArchitectureMismatch {
		_, _ = io.WriteString(stderr, "warning: this image cannot be launched on the current host architecture\n")
	}
	item, err := appManager.Info(result.Manifest.ID)
	if err == nil && !item.RemoteUpdateSupported {
		if item.RemoteUpdateBlocked {
			_, _ = io.WriteString(stdout, "Remote updates: blocked by the HTTPS-only policy; use a local replacement AppImage\n")
		} else {
			_, _ = io.WriteString(stdout, "Remote updates: unavailable; use a local replacement AppImage\n")
		}
	}
	for _, warning := range result.Warnings {
		_, _ = fmt.Fprintf(stderr, "warning: %s\n", warning)
	}
	if result.IntegrationIncomplete {
		_, _ = io.WriteString(stderr, "warning: run `omai repair` to retry desktop integration\n")
	}
}

func runOpen(args []string, appManager *manager.Manager, stdin io.Reader, stdout, stderr io.Writer, interactive bool) int {
	action, options, source, err := parseOpenArgs(args)
	if err != nil {
		return usageError(stderr, "%v", err)
	}
	target, err := appManager.InspectOpenTarget(source)
	if err != nil {
		return runtimeError(stderr, "%v", err)
	}
	if err := appManager.ValidateLaunchArchitecture(target.Architecture); err != nil {
		return runtimeError(stderr, "%v", err)
	}
	if target.Managed {
		if err := appManager.RunManaged(target); err != nil {
			return runtimeError(stderr, "%v", err)
		}
		return ExitSuccess
	}
	if action == "" {
		if !interactive {
			return usageError(stderr, "unmanaged AppImages require --install-and-run or --run-once without an interactive terminal")
		}
		action, err = promptOpenAction(stdin, stdout, target, options, appManager)
		if err != nil {
			return runtimeError(stderr, "%v", err)
		}
		if action == "cancel" {
			_, _ = io.WriteString(stdout, "Open cancelled.\n")
			return ExitSuccess
		}
	}
	if action == "run-once" {
		if installOptionsPresent(options) {
			return usageError(stderr, "--run-once does not accept install options")
		}
		if target.NeedsExecute {
			_, _ = io.WriteString(stderr, "The selected file is not executable; OMAI will add only owner-execute permission before launch.\n")
		}
		if err := appManager.RunOnce(target); err != nil {
			return runtimeError(stderr, "%v", err)
		}
		return ExitSuccess
	}
	if action != "install-and-run" {
		return usageError(stderr, "%s", commandUsage("open"))
	}
	result, cancelled, err := installWithConsent(source, options, appManager, stdin, stderr, interactive)
	if err != nil {
		return runtimeError(stderr, "%v", err)
	}
	if cancelled {
		_, _ = io.WriteString(stdout, "Install and run cancelled.\n")
		return ExitSuccess
	}
	printInstallResult(stdout, stderr, result, appManager)
	managedTarget := manager.OpenTarget{
		Path:         result.PayloadPath,
		Managed:      true,
		Architecture: appimage.Architecture(result.Manifest.Architecture),
	}
	if err := appManager.RunManaged(managedTarget); err != nil {
		return runtimeError(stderr, "%v", err)
	}
	return ExitSuccess
}

func promptOpenAction(
	stdin io.Reader,
	stdout io.Writer,
	target manager.OpenTarget,
	options manager.InstallOptions,
	appManager *manager.Manager,
) (string, error) {
	copyMode := appManager.InstallMode()
	if options.Copy != nil {
		if *options.Copy {
			copyMode = "copy"
		} else {
			copyMode = "move"
		}
	}
	destination := appManager.StoreRoot()
	_, _ = fmt.Fprintf(stdout,
		"This AppImage is not managed.\nInstall and run: import using %s mode into %s, then launch the managed copy.\nRun once: launch %s without registering it%s.\n[1] Install and run  [2] Run once (default)  [3] Cancel\nSelection [2]: ",
		copyMode, destination, target.Path, ownerExecuteDescription(target.NeedsExecute))
	reader := bufio.NewReader(stdin)
	for {
		line, err := reader.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return "", err
		}
		// End-of-input cancels, even when a partial answer was buffered.
		if errors.Is(err, io.EOF) {
			return "cancel", nil
		}
		switch strings.TrimSpace(line) {
		case "", "2":
			return "run-once", nil
		case "1":
			return "install-and-run", nil
		case "3":
			return "cancel", nil
		default:
			_, _ = io.WriteString(stdout, "Choose 1, 2, or 3. Selection [2]: ")
		}
	}
}

func ownerExecuteDescription(needsExecute bool) string {
	if needsExecute {
		return "; OMAI will add only owner-execute permission if needed"
	}
	return ""
}

func runList(args []string, appManager *manager.Manager, stdout, stderr io.Writer) int {
	jsonOutput := false
	for _, argument := range args {
		if argument == "--json" {
			jsonOutput = true
		} else {
			return usageError(stderr, "%s", commandUsage("list"))
		}
	}
	items, err := appManager.List()
	if err != nil {
		return runtimeError(stderr, "%v", err)
	}
	if jsonOutput {
		return writeJSON(stdout, items, stderr)
	}
	if len(items) == 0 {
		_, _ = io.WriteString(stdout, "No managed AppImages.\n")
		return ExitSuccess
	}
	_, _ = fmt.Fprintf(stdout, "%-32s %-24s %-20s %-14s %-12s %-8s %-8s %s\n",
		"ID", "NAME", "COMMAND", "VERSION", "ARCH", "STATUS", "UPDATES", "LOCATION")
	for _, item := range items {
		version := "unknown"
		if item.Manifest.Version != nil {
			version = *item.Manifest.Version
		}
		status := "ok"
		if !item.PayloadExists {
			status = "missing"
		} else if !item.PayloadIntact {
			status = "modified"
		}
		updates := "no"
		if item.RemoteUpdateSupported {
			updates = "yes"
		} else if item.RemoteUpdateBlocked {
			updates = "blocked"
		}
		_, _ = fmt.Fprintf(stdout, "%-32s %-24s %-20s %-14s %-12s %-8s %-8s %s\n",
			item.Manifest.ID, item.Manifest.DisplayName, item.Manifest.CommandName, version,
			item.Manifest.Architecture, status, updates, item.PayloadPath)
	}
	return ExitSuccess
}

func runInfo(args []string, appManager *manager.Manager, stdin io.Reader, stdout, stderr io.Writer, interactive bool) int {
	if len(args) != 1 {
		return usageError(stderr, "%s", commandUsage("info"))
	}
	id, proceed, code := resolveAppTarget(appManager, args[0], stdin, stderr, interactive)
	if code != ExitSuccess {
		return code
	}
	if !proceed {
		return ExitSuccess
	}
	item, err := appManager.Info(id)
	if err != nil {
		return runtimeError(stderr, "%v", err)
	}
	value := item.Manifest
	_, _ = fmt.Fprintf(stdout, "ID: %s\nName: %s\nCommand: %s\nPath: %s\nIdentity source: %s\nArchitecture: %s\n",
		value.ID, value.DisplayName, value.CommandName, item.PayloadPath, value.IdentitySource, value.Architecture)
	if value.Version != nil {
		_, _ = fmt.Fprintf(stdout, "Version: %s\n", *value.Version)
	}
	if !item.PayloadExists {
		_, _ = io.WriteString(stdout, "Payload: missing\n")
	} else if !item.PayloadIntact {
		_, _ = io.WriteString(stdout, "Payload: modified (use `omai relink`)\n")
	}
	switch {
	case item.RemoteUpdateSupported:
		_, _ = io.WriteString(stdout, "Remote update: supported (run `omai check-updates` to check)\n")
	case item.RemoteUpdateBlocked:
		_, _ = io.WriteString(stdout, "Remote update: blocked by the HTTPS-only policy; use a local replacement AppImage\n")
	default:
		_, _ = io.WriteString(stdout, "Remote update: unavailable; use a local replacement AppImage\n")
	}
	return ExitSuccess
}

func runCheckUpdates(args []string, appManager *manager.Manager, stdin io.Reader, stdout, stderr io.Writer, interactive bool) int {
	jsonOutput := false
	var ids []string
	for _, argument := range args {
		switch argument {
		case "--json":
			jsonOutput = true
		default:
			if strings.HasPrefix(argument, "-") {
				return usageError(stderr, "%s", commandUsage("check-updates"))
			}
			ids = append(ids, argument)
		}
	}
	for index, query := range ids {
		id, proceed, code := resolveAppTarget(appManager, query, stdin, stderr, interactive)
		if code != ExitSuccess {
			return code
		}
		if !proceed {
			return ExitSuccess
		}
		ids[index] = id
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	results, err := appManager.CheckUpdates(ctx, ids...)
	if err != nil {
		return runtimeError(stderr, "%v", err)
	}
	failed := false
	for _, result := range results {
		if result.Err != nil || result.Result.Status == update.StatusFailed || result.Result.Status == update.StatusBlocked {
			failed = true
		}
	}
	if jsonOutput {
		output := make([]updateOutput, 0, len(results))
		for _, result := range results {
			output = append(output, updateOutput{ID: result.ID, Status: result.Result.Status, Check: &result.Result, Error: errorString(result.Err)})
		}
		code := writeJSON(stdout, output, stderr)
		if code != ExitSuccess {
			return code
		}
	} else {
		for _, result := range results {
			printUpdateCheck(stdout, result)
		}
	}
	if failed {
		return ExitFailure
	}
	return ExitSuccess
}

func runUpdate(args []string, appManager *manager.Manager, stdin io.Reader, stdout, stderr io.Writer, interactive bool) int {
	all, yes, jsonOutput, ids, err := parseUpdateArgs(args)
	if err != nil {
		return usageError(stderr, "%v", err)
	}
	if all == (len(ids) != 0) || !all && len(ids) != 1 {
		return usageError(stderr, "%s", commandUsage("update"))
	}
	if !all {
		id, proceed, code := resolveAppTarget(appManager, ids[0], stdin, stderr, interactive)
		if code != ExitSuccess {
			return code
		}
		if !proceed {
			return ExitSuccess
		}
		ids[0] = id
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	checks, available, checkFailed, err := collectUpdateChecks(ctx, appManager, all, ids, jsonOutput, stderr)
	if err != nil {
		return runtimeError(stderr, "%v", err)
	}
	if len(available) == 0 {
		return reportNoAvailableUpdates(stdout, stderr, checks, checkFailed, all, jsonOutput)
	}
	if !yes {
		if !interactive {
			return usageError(stderr, "update requires confirmation; use --yes for non-interactive use")
		}
		prompt := "Apply the available update"
		if all {
			prompt += "s"
		}
		confirmed, promptErr := confirm(stdin, stderr, prompt+"? [y/N] ", false)
		if promptErr != nil {
			return runtimeError(stderr, "%v", promptErr)
		}
		if !confirmed {
			_, _ = io.WriteString(stdout, "Update cancelled.\n")
			return ExitSuccess
		}
	}

	results, failed := applyAvailableUpdates(ctx, appManager, checks, stderr)
	if jsonOutput {
		if code := writeJSON(stdout, results, stderr); code != ExitSuccess {
			return code
		}
	} else {
		reportAppliedUpdates(stdout, stderr, results)
	}
	if failed {
		return ExitFailure
	}
	return ExitSuccess
}

func collectUpdateChecks(ctx context.Context, appManager *manager.Manager, all bool, ids []string,
	jsonOutput bool, stderr io.Writer) ([]manager.UpdateCheck, []manager.UpdateCheck, bool, error) {
	var checks []manager.UpdateCheck
	var err error
	if all {
		checks, err = appManager.CheckUpdates(ctx)
	} else {
		checks, err = appManager.CheckUpdates(ctx, ids[0])
	}
	if err != nil {
		return nil, nil, false, err
	}
	available := make([]manager.UpdateCheck, 0, len(checks))
	checkFailed := false
	for _, result := range checks {
		if !jsonOutput {
			printUpdateCheck(stderr, result)
		}
		if result.Result.Status == update.StatusAvailable && result.Err == nil {
			available = append(available, result)
		}
		if result.Err != nil || result.Result.Status == update.StatusFailed || result.Result.Status == update.StatusBlocked ||
			(!all && len(checks) == 1 && result.Result.Status == update.StatusUnsupported) {
			checkFailed = true
		}
	}
	return checks, available, checkFailed, nil
}

func reportNoAvailableUpdates(stdout, stderr io.Writer, checks []manager.UpdateCheck,
	checkFailed, all, jsonOutput bool) int {
	if jsonOutput {
		output := make([]updateOutput, 0, len(checks))
		for _, checked := range checks {
			output = append(output, updateOutput{
				ID: checked.ID, Status: checked.Result.Status, Check: &checked.Result, Error: errorString(checked.Err),
			})
		}
		if code := writeJSON(stdout, output, stderr); code != ExitSuccess {
			return code
		}
		if checkFailed {
			return ExitFailure
		}
		return ExitSuccess
	}
	if !all && len(checks) == 1 {
		status := checks[0].Result.Status
		if status == update.StatusCurrent {
			_, _ = fmt.Fprintf(stdout, "%s is already current.\n", checks[0].ID)
			return ExitSuccess
		}
		if checks[0].Err != nil {
			return runtimeError(stderr, "%v", checks[0].Err)
		}
		switch status {
		case update.StatusUnsupported:
			return runtimeError(stderr, "app %q has no supported embedded zsync update source; replace it with a local AppImage", checks[0].ID)
		case update.StatusBlocked:
			return runtimeError(stderr, "app %q has an update source blocked by HTTPS policy", checks[0].ID)
		default:
			return runtimeError(stderr, "cannot update %s: status is %s", checks[0].ID, status)
		}
	}
	_, _ = io.WriteString(stdout, "No applicable remote updates.\n")
	if checkFailed {
		return ExitFailure
	}
	return ExitSuccess
}

func applyAvailableUpdates(ctx context.Context, appManager *manager.Manager,
	checks []manager.UpdateCheck, stderr io.Writer) ([]updateOutput, bool) {
	results := make([]updateOutput, 0, len(checks))
	failed := false
	for _, checked := range checks {
		output := updateOutput{ID: checked.ID, Status: checked.Result.Status, Check: &checked.Result, Error: errorString(checked.Err)}
		if checked.Result.Status == update.StatusAvailable && checked.Err == nil {
			result, applyErr := appManager.ApplyUpdate(ctx, checked.ID)
			if applyErr != nil {
				output.Error = applyErr.Error()
				failed = true
			} else {
				output.Applied = &result
				output.Status = update.StatusCurrent
				for _, warning := range result.Warnings {
					_, _ = fmt.Fprintf(stderr, "warning: %s\n", warning)
				}
			}
		} else if checked.Result.Status == update.StatusFailed || checked.Result.Status == update.StatusBlocked {
			failed = true
		}
		results = append(results, output)
	}
	return results, failed
}

func reportAppliedUpdates(stdout, stderr io.Writer, results []updateOutput) {
	for _, result := range results {
		if result.Applied != nil {
			_, _ = fmt.Fprintf(stdout, "Updated %s from %s (%d bytes).\n", result.ID, result.Applied.Host, result.Applied.Bytes)
			if result.Applied.Integrity != "" {
				_, _ = fmt.Fprintf(stderr, "notice: %s\n", result.Applied.Integrity)
			}
		} else if result.Error != "" {
			_, _ = fmt.Fprintf(stderr, "error: %s: %s\n", result.ID, result.Error)
		}
	}
}

type updateOutput struct {
	ID      string                     `json:"id"`
	Status  update.Status              `json:"status"`
	Check   *update.CheckResult        `json:"check,omitempty"`
	Applied *manager.ApplyUpdateResult `json:"applied,omitempty"`
	Error   string                     `json:"error,omitempty"`
}

func printUpdateCheck(writer io.Writer, result manager.UpdateCheck) {
	if result.Err != nil {
		_, _ = fmt.Fprintf(writer, "%s: failed (%v)\n", result.ID, result.Err)
		return
	}
	if result.Result.Host != "" {
		_, _ = fmt.Fprintf(writer, "%s: %s (%s)\n", result.ID, result.Result.Status, result.Result.Host)
	} else {
		_, _ = fmt.Fprintf(writer, "%s: %s\n", result.ID, result.Result.Status)
	}
	if result.Result.Integrity != "" {
		_, _ = fmt.Fprintf(writer, "  notice: %s\n", result.Result.Integrity)
	}
}

func runRemove(args []string, appManager *manager.Manager, stdin io.Reader, stdout, stderr io.Writer, interactive bool) int {
	yes := false
	var ids []string
	for _, argument := range args {
		if argument == "--yes" {
			yes = true
		} else if strings.HasPrefix(argument, "-") {
			return usageError(stderr, "%s", commandUsage("remove"))
		} else {
			ids = append(ids, argument)
		}
	}
	if len(ids) != 1 {
		return usageError(stderr, "%s", commandUsage("remove"))
	}
	id, proceed, code := resolveAppTarget(appManager, ids[0], stdin, stderr, interactive)
	if code != ExitSuccess {
		return code
	}
	if !proceed {
		return ExitSuccess
	}
	item, err := appManager.Info(id)
	if err != nil {
		return runtimeError(stderr, "%v", err)
	}
	if !yes {
		if !interactive {
			return usageError(stderr, "remove requires confirmation; use --yes for non-interactive use")
		}
		prompt := fmt.Sprintf("Permanently remove %s (%s)? [y/N] ",
			item.Manifest.DisplayName, item.Manifest.ID)
		if item.PayloadExists && !item.PayloadIntact {
			prompt = fmt.Sprintf("Remove %s (%s) and leave its modified payload at %s? [y/N] ",
				item.Manifest.DisplayName, item.Manifest.ID, item.PayloadPath)
		}
		confirmed, promptErr := confirm(stdin, stderr,
			prompt, false)
		if promptErr != nil {
			return runtimeError(stderr, "%v", promptErr)
		}
		if !confirmed {
			_, _ = io.WriteString(stdout, "Removal cancelled.\n")
			return ExitSuccess
		}
	}
	result, err := appManager.Remove(item.Manifest.ID)
	if err != nil {
		return runtimeError(stderr, "%v", err)
	}
	_, _ = fmt.Fprintf(stdout, "Removed %s (%s).\n", result.Manifest.DisplayName, result.Manifest.ID)
	for _, warning := range result.Warnings {
		_, _ = fmt.Fprintf(stderr, "warning: %s\n", warning)
	}
	return ExitSuccess
}

func runRelink(args []string, appManager *manager.Manager, stdin io.Reader, stdout, stderr io.Writer, interactive bool) int {
	var copyMode *bool
	var positional []string
	positionalOnly := false
	for index := 0; index < len(args); index++ {
		if !positionalOnly && args[index] == "--" {
			positionalOnly = true
			continue
		}
		if !positionalOnly {
			switch args[index] {
			case "--copy":
				copyMode = boolPointer(true)
				continue
			case "--move":
				copyMode = boolPointer(false)
				continue
			}
			if strings.HasPrefix(args[index], "-") {
				return usageError(stderr, "%s", commandUsage("relink"))
			}
		}
		positional = append(positional, args[index])
	}
	if len(positional) != 2 {
		return usageError(stderr, "%s", commandUsage("relink"))
	}
	id, proceed, code := resolveAppTarget(appManager, positional[0], stdin, stderr, interactive)
	if code != ExitSuccess {
		return code
	}
	if !proceed {
		return ExitSuccess
	}
	result, err := appManager.Relink(id, positional[1], copyMode)
	if err != nil {
		return runtimeError(stderr, "%v", err)
	}
	printInstallResult(stdout, stderr, result, appManager)
	return ExitSuccess
}

func runRepair(args []string, appManager *manager.Manager, stdin io.Reader, stdout, stderr io.Writer, interactive bool) int {
	if len(args) > 1 || len(args) == 1 && strings.HasPrefix(args[0], "-") {
		return usageError(stderr, "%s", commandUsage("repair"))
	}
	id := ""
	if len(args) == 1 {
		resolved, proceed, code := resolveAppTarget(appManager, args[0], stdin, stderr, interactive)
		if code != ExitSuccess {
			return code
		}
		if !proceed {
			return ExitSuccess
		}
		id = resolved
	}
	results, err := appManager.Repair(id)
	if err != nil {
		return runtimeError(stderr, "%v", err)
	}
	failed := false
	for _, result := range results {
		if result.Err != nil {
			failed = true
			_, _ = fmt.Fprintf(stderr, "error: %s: %v\n", result.ID, result.Err)
			continue
		}
		if result.Repaired {
			_, _ = fmt.Fprintf(stdout, "Repaired %s.\n", result.ID)
		}
		for _, warning := range result.Warnings {
			_, _ = fmt.Fprintf(stderr, "warning: %s: %s\n", result.ID, warning)
		}
	}
	if failed {
		return ExitFailure
	}
	return ExitSuccess
}

func runRename(args []string, appManager *manager.Manager, stdin io.Reader, stdout, stderr io.Writer, interactive bool) int {
	var id, command string
	for index := 0; index < len(args); index++ {
		if args[index] == "--command" {
			if index+1 >= len(args) || command != "" {
				return usageError(stderr, "%s", commandUsage("rename"))
			}
			index++
			command = args[index]
		} else if strings.HasPrefix(args[index], "-") {
			return usageError(stderr, "%s", commandUsage("rename"))
		} else if id == "" {
			id = args[index]
		} else {
			return usageError(stderr, "%s", commandUsage("rename"))
		}
	}
	if id == "" || command == "" {
		return usageError(stderr, "%s", commandUsage("rename"))
	}
	resolved, proceed, code := resolveAppTarget(appManager, id, stdin, stderr, interactive)
	if code != ExitSuccess {
		return code
	}
	if !proceed {
		return ExitSuccess
	}
	result, err := appManager.Rename(resolved, command)
	if err != nil {
		return runtimeError(stderr, "%v", err)
	}
	_, _ = fmt.Fprintf(stdout, "Renamed command to %s for %s (%s).\n", result.Manifest.CommandName, result.Manifest.DisplayName, result.Manifest.ID)
	for _, warning := range result.Warnings {
		_, _ = fmt.Fprintf(stderr, "warning: %s\n", warning)
	}
	return ExitSuccess
}

func reconcileDesktopSettings(paths xdg.Paths, settings config.Config, stderr io.Writer) error {
	desktopDir, warnings := xdg.ResolveDesktop(paths)
	for _, warning := range warnings {
		_, _ = fmt.Fprintf(stderr, "warning: %s\n", warning)
	}
	appManager, err := manager.New(paths.DataHome, desktopDir, settings)
	if err != nil {
		return err
	}
	results, err := appManager.Repair("")
	if err != nil {
		return err
	}
	var failures []string
	for _, result := range results {
		if result.Err != nil {
			failures = append(failures, result.ID+": "+result.Err.Error())
		}
		for _, warning := range result.Warnings {
			_, _ = fmt.Fprintf(stderr, "warning: %s: %s\n", result.ID, warning)
		}
	}
	if len(failures) != 0 {
		return errors.New(strings.Join(failures, "; "))
	}
	return nil
}

// isInteractive reports whether prompts can be shown and answered. Prompts
// are written to stderr, so both the input and prompt streams must be
// terminals even when stdout is redirected.
func isInteractive(stdin io.Reader, stderr io.Writer) bool {
	input, inputOK := stdin.(*os.File)
	promptOutput, outputOK := stderr.(*os.File)
	if !inputOK || !outputOK {
		return false
	}
	_, inputErr := unix.IoctlGetTermios(int(input.Fd()), unix.TCGETS)
	_, outputErr := unix.IoctlGetTermios(int(promptOutput.Fd()), unix.TCGETS)
	return inputErr == nil && outputErr == nil
}

// confirm writes prompt to promptOutput and reads one answer from stdin.
// End-of-input chooses the supplied default rather than looping.
func confirm(stdin io.Reader, promptOutput io.Writer, prompt string, defaultYes bool) (bool, error) {
	_, _ = io.WriteString(promptOutput, prompt)
	reader := bufio.NewReader(stdin)
	line, err := reader.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return false, err
	}
	answer := strings.ToLower(strings.TrimSpace(line))
	if answer == "" {
		return defaultYes, nil
	}
	return answer == "y" || answer == "yes", nil
}

func writeJSON(stdout io.Writer, value any, stderr io.Writer) int {
	encoder := json.NewEncoder(stdout)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(value); err != nil {
		return runtimeError(stderr, "encode JSON output: %v", err)
	}
	return ExitSuccess
}

func errorString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

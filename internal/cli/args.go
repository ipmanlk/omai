package cli

import (
	"fmt"
	"strings"

	"omai/internal/manager"
)

func parseInstallArgs(args []string) (manager.InstallOptions, string, error) {
	var options manager.InstallOptions
	var source string
	positionalOnly := false
	for index := 0; index < len(args); index++ {
		argument := args[index]
		if !positionalOnly && argument == "--" {
			positionalOnly = true
			continue
		}
		if !positionalOnly {
			switch argument {
			case "--copy":
				options.Copy = boolPointer(true)
			case "--move":
				options.Copy = boolPointer(false)
			case "--replace":
				options.Replace = true
			case "--force-integration":
				options.ForceIntegration = true
			case "--menu-entry":
				options.MenuEntry = boolPointer(true)
			case "--no-menu-entry":
				options.MenuEntry = boolPointer(false)
			case "--desktop-shortcut":
				options.DesktopShortcut = boolPointer(true)
			case "--no-desktop-shortcut":
				options.DesktopShortcut = boolPointer(false)
			case "--id", "--command":
				if index+1 >= len(args) {
					return options, "", fmt.Errorf("%s requires a value", argument)
				}
				index++
				if argument == "--id" {
					options.ID = args[index]
				} else {
					options.CommandName = args[index]
				}
			default:
				if strings.HasPrefix(argument, "-") {
					return options, "", fmt.Errorf("unknown install option %q", argument)
				}
				if source != "" {
					return options, "", fmt.Errorf("install accepts exactly one FILE")
				}
				source = argument
				continue
			}
			continue
		}
		if source != "" {
			return options, "", fmt.Errorf("install accepts exactly one FILE")
		}
		source = argument
	}
	if source == "" {
		return options, "", fmt.Errorf("%s", commandUsage("install"))
	}
	return options, source, nil
}

func parseOpenArgs(args []string) (string, manager.InstallOptions, string, error) {
	var action string
	var options manager.InstallOptions
	var source string
	positionalOnly := false
	for index := 0; index < len(args); index++ {
		argument := args[index]
		if !positionalOnly && argument == "--" {
			positionalOnly = true
			continue
		}
		if !positionalOnly {
			switch argument {
			case "--install-and-run":
				if action != "" {
					return "", options, "", fmt.Errorf("--install-and-run and --run-once are mutually exclusive")
				}
				action = "install-and-run"
			case "--run-once":
				if action != "" {
					return "", options, "", fmt.Errorf("--install-and-run and --run-once are mutually exclusive")
				}
				action = "run-once"
			case "--copy":
				options.Copy = boolPointer(true)
			case "--move":
				options.Copy = boolPointer(false)
			case "--replace":
				options.Replace = true
			case "--force-integration":
				options.ForceIntegration = true
			case "--menu-entry":
				options.MenuEntry = boolPointer(true)
			case "--no-menu-entry":
				options.MenuEntry = boolPointer(false)
			case "--desktop-shortcut":
				options.DesktopShortcut = boolPointer(true)
			case "--no-desktop-shortcut":
				options.DesktopShortcut = boolPointer(false)
			case "--id", "--command":
				if index+1 >= len(args) {
					return "", options, "", fmt.Errorf("%s requires a value", argument)
				}
				index++
				if argument == "--id" {
					options.ID = args[index]
				} else {
					options.CommandName = args[index]
				}
			default:
				if strings.HasPrefix(argument, "-") {
					return "", options, "", fmt.Errorf("unknown open option %q", argument)
				}
				if source != "" {
					return "", options, "", fmt.Errorf("open accepts exactly one FILE")
				}
				source = argument
				continue
			}
			continue
		}
		if source != "" {
			return "", options, "", fmt.Errorf("open accepts exactly one FILE")
		}
		source = argument
	}
	if source == "" {
		return "", options, "", fmt.Errorf("%s", commandUsage("open"))
	}
	if action == "run-once" && installOptionsPresent(options) {
		return "", options, "", fmt.Errorf("--run-once cannot be combined with install options")
	}
	if action != "install-and-run" && options.Replace {
		return "", options, "", fmt.Errorf("--replace applies only with --install-and-run")
	}
	return action, options, source, nil
}

func parseUpdateArgs(args []string) (bool, bool, bool, []string, error) {
	var all, yes, jsonOutput bool
	var ids []string
	for _, argument := range args {
		switch argument {
		case "--all":
			if all {
				return false, false, false, nil, fmt.Errorf("--all may be specified only once")
			}
			all = true
		case "--yes":
			yes = true
		case "--json":
			jsonOutput = true
		default:
			if strings.HasPrefix(argument, "-") {
				return false, false, false, nil, fmt.Errorf("unknown update option %q", argument)
			}
			ids = append(ids, argument)
		}
	}
	return all, yes, jsonOutput, ids, nil
}

func validateCommandSyntax(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("missing command")
	}
	switch args[0] {
	case "install":
		_, _, err := parseInstallArgs(args[1:])
		return err
	case "open":
		_, _, _, err := parseOpenArgs(args[1:])
		return err
	case "list":
		for _, argument := range args[1:] {
			if argument != "--json" {
				return fmt.Errorf("%s", commandUsage("list"))
			}
		}
	case "info":
		if len(args) != 2 {
			return fmt.Errorf("%s", commandUsage("info"))
		}
	case "check-updates":
		for _, argument := range args[1:] {
			if strings.HasPrefix(argument, "-") && argument != "--json" {
				return fmt.Errorf("%s", commandUsage("check-updates"))
			}
		}
	case "update":
		all, _, _, ids, err := parseUpdateArgs(args[1:])
		if err != nil {
			return err
		}
		if (all && len(ids) != 0) || (!all && len(ids) != 1) {
			return fmt.Errorf("%s", commandUsage("update"))
		}
	case "remove":
		positional := 0
		for _, argument := range args[1:] {
			if argument == "--yes" {
				continue
			}
			if strings.HasPrefix(argument, "-") {
				return fmt.Errorf("%s", commandUsage("remove"))
			}
			positional++
		}
		if positional != 1 {
			return fmt.Errorf("%s", commandUsage("remove"))
		}
	case "relink":
		positional := 0
		positionalOnly := false
		for _, argument := range args[1:] {
			if !positionalOnly && argument == "--" {
				positionalOnly = true
				continue
			}
			if positionalOnly {
				positional++
				continue
			}
			switch argument {
			case "--copy", "--move":
				continue
			default:
				if strings.HasPrefix(argument, "-") {
					return fmt.Errorf("%s", commandUsage("relink"))
				}
				positional++
			}
		}
		if positional != 2 {
			return fmt.Errorf("%s", commandUsage("relink"))
		}
	case "repair":
		if len(args) > 2 || len(args) == 2 && strings.HasPrefix(args[1], "-") {
			return fmt.Errorf("%s", commandUsage("repair"))
		}
	case "rename":
		idCount, commandCount := 0, 0
		for index := 1; index < len(args); index++ {
			if args[index] == "--command" {
				if index+1 >= len(args) || commandCount != 0 {
					return fmt.Errorf("%s", commandUsage("rename"))
				}
				commandCount++
				index++
			} else if strings.HasPrefix(args[index], "-") {
				return fmt.Errorf("%s", commandUsage("rename"))
			} else {
				idCount++
			}
		}
		if idCount != 1 || commandCount != 1 {
			return fmt.Errorf("%s", commandUsage("rename"))
		}
	}
	return nil
}

func installOptionsPresent(options manager.InstallOptions) bool {
	return options.ID != "" ||
		options.CommandName != "" ||
		options.Replace ||
		options.Copy != nil ||
		options.MenuEntry != nil ||
		options.DesktopShortcut != nil ||
		options.ForceIntegration
}

func boolPointer(value bool) *bool {
	return &value
}

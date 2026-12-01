package manager

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"omai/internal/desktop"
	"omai/internal/manifest"
)

type RemoveResult struct {
	Manifest          manifest.Manifest
	PayloadLeftBehind bool
	Warnings          []string
}

type RepairResult struct {
	ID       string
	Repaired bool
	Warnings []string
	Err      error
}

type RenameResult struct {
	Manifest              manifest.Manifest
	OldPayloadPath        string
	NewPayloadPath        string
	IntegrationIncomplete bool
	Warnings              []string
}

// Remove deletes only the selected app's managed payload, manifest, and
// integration outputs. Confirmation is a CLI concern; this method performs
// the already-authorized operation.
func (manager *Manager) Remove(id string) (RemoveResult, error) {
	resolvedID, err := manager.ResolveID(id)
	if err != nil {
		return RemoveResult{}, err
	}
	id = resolvedID
	lock, err := manager.store.Lock(id)
	if err != nil {
		return RemoveResult{}, err
	}
	defer lock.Close()

	value, err := manager.store.Load(id)
	if err != nil {
		return RemoveResult{}, err
	}
	payloadPath, err := manager.store.PayloadPath(value.CommandName)
	if err != nil {
		return RemoveResult{}, err
	}
	preservePayload := false
	payloadInfo, payloadStatErr := os.Lstat(payloadPath)
	if payloadStatErr == nil {
		preservePayload = !payloadInfo.Mode().IsRegular()
		if !preservePayload {
			intact, checkErr := manager.payloadMatches(value)
			if checkErr != nil {
				return RemoveResult{}, checkErr
			}
			preservePayload = !intact
		}
	} else if !errors.Is(payloadStatErr, os.ErrNotExist) {
		return RemoveResult{}, fmt.Errorf("inspect managed payload %q: %w", payloadPath, payloadStatErr)
	}
	plan, err := manager.desktop.Prepare(desktop.App{
		Entry: desktop.Entry{
			ID:          value.ID,
			DisplayName: value.DisplayName,
			CommandPath: payloadPath,
			IconName:    value.IconName,
		},
		PreviousIconSHA256: value.IconSHA256,
	}, desktop.Options{})
	if err != nil {
		return RemoveResult{}, err
	}
	stage, err := manager.desktop.Stage(plan)
	if err != nil {
		return RemoveResult{}, fmt.Errorf("stage removal integration: %w", err)
	}
	defer stage.Cleanup()
	warnings, integrationErr := manager.desktop.Commit(stage)
	result := RemoveResult{
		Manifest:          value,
		PayloadLeftBehind: preservePayload,
		Warnings:          warnings,
	}
	if preservePayload {
		result.Warnings = append(result.Warnings,
			"left modified or non-regular payload unchanged at "+payloadPath)
	}
	if integrationErr != nil {
		return result, fmt.Errorf("remove desktop integration: %w", integrationErr)
	}
	if err := manager.store.Remove(id, value.CommandName, !preservePayload); err != nil {
		return result, err
	}
	return result, nil
}

// Relink validates a user-supplied AppImage and restores it at the canonical
// command path recorded in the existing manifest.
func (manager *Manager) Relink(id, source string, copyOverride *bool) (InstallResult, error) {
	resolvedID, err := manager.ResolveID(id)
	if err != nil {
		return InstallResult{}, err
	}
	id = resolvedID
	value, err := manager.store.Load(id)
	if err != nil {
		return InstallResult{}, err
	}
	intact, err := manager.payloadMatches(value)
	if err != nil {
		return InstallResult{}, err
	}
	if intact {
		return InstallResult{}, fmt.Errorf("managed payload for %q is already present and matches its manifest", id)
	}
	options := InstallOptions{
		ID:             id,
		CommandName:    value.CommandName,
		Replace:        true,
		Copy:           copyOverride,
		identitySource: &value.IdentitySource,
		skipDuplicate:  true,
	}
	result, err := manager.Install(source, options)
	if err != nil {
		return result, err
	}
	return result, nil
}

// Repair reconciles OMAI-owned launchers and icons with the saved global and
// per-app preferences. A bad app does not prevent other entries from repair.
func (manager *Manager) Repair(id string) ([]RepairResult, error) {
	var values []manifest.Manifest
	if id == "" {
		var err error
		values, err = manager.store.List()
		if err != nil {
			return nil, err
		}
	} else {
		resolvedID, err := manager.ResolveID(id)
		if err != nil {
			return nil, err
		}
		id = resolvedID
		value, err := manager.store.Load(id)
		if err != nil {
			return nil, err
		}
		values = []manifest.Manifest{value}
	}
	results := make([]RepairResult, 0, len(values))
	for _, value := range values {
		results = append(results, manager.repairOne(value))
	}
	return results, nil
}

func (manager *Manager) repairOne(value manifest.Manifest) RepairResult {
	result := RepairResult{ID: value.ID}
	lock, err := manager.store.Lock(value.ID)
	if err != nil {
		result.Err = err
		return result
	}
	defer lock.Close()
	value, err = manager.store.Load(value.ID)
	if err != nil {
		result.Err = err
		return result
	}
	payloadPath, err := manager.store.PayloadPath(value.CommandName)
	if err != nil {
		result.Err = err
		return result
	}
	intact, err := manager.payloadMatches(value)
	if err != nil {
		result.Err = err
		return result
	}
	if !intact {
		result.Err = fmt.Errorf("managed payload is missing or differs from its manifest; use `omai relink %s FILE`", value.ID)
		return result
	}
	image, err := manager.inspector.Inspect(payloadPath)
	if err != nil {
		result.Err = fmt.Errorf("inspect managed AppImage: %w", err)
		return result
	}
	menuEnabled := manager.config.Desktop.MenuEntry && (value.MenuEntry == nil || *value.MenuEntry)
	shortcutEnabled := manager.config.Desktop.DesktopShortcut && (value.DesktopShortcut == nil || *value.DesktopShortcut)
	plan, err := manager.desktop.Prepare(manager.desktopApp(value.ID, image.Metadata, payloadPath, value.IconSHA256, image.Architecture), desktop.Options{
		MenuEntry:        menuEnabled,
		DesktopShortcut:  shortcutEnabled,
		RespectOptOut:    manager.config.Desktop.RespectAppImageOptOut,
		ForceIntegration: value.IntegrationOverride,
	})
	if err != nil {
		result.Err = err
		return result
	}
	stage, err := manager.desktop.Stage(plan)
	if err != nil {
		result.Err = err
		return result
	}
	defer stage.Cleanup()
	warnings, err := manager.desktop.Commit(stage)
	result.Warnings = append(result.Warnings, warnings...)
	if err != nil {
		result.Err = err
		return result
	}
	value.DisplayName = sanitizeDisplayName(image.Metadata.DisplayName, value.DisplayName)
	value.Comment = sanitizeComment(image.Metadata.Comment)
	value.Categories = sanitizeCategories(image.Metadata.Categories)
	value.IntegrationOptOut = image.Metadata.IntegrationOptOut
	value.IconName = plan.IconName
	value.IconSHA256 = plan.IconSHA256
	value.Architecture = string(image.Architecture)
	value.Version = sanitizeVersion(optionalString(image.Metadata.Version))
	if err := manager.store.WriteManifest(value); err != nil {
		result.Err = fmt.Errorf("integration repaired but manifest metadata was not saved: %w", err)
		return result
	}
	result.Repaired = true
	return result
}

// Rename changes only the command filename; the stable app ID and its
// installation timestamp remain unchanged.
func (manager *Manager) Rename(id, newCommand string) (RenameResult, error) {
	if !manifest.ValidCommandName(newCommand) || isReservedCommand(newCommand) {
		return RenameResult{}, fmt.Errorf("invalid or reserved command name %q", newCommand)
	}
	resolvedID, err := manager.ResolveID(id)
	if err != nil {
		return RenameResult{}, err
	}
	id = resolvedID
	lock, err := manager.store.Lock(id)
	if err != nil {
		return RenameResult{}, err
	}
	defer lock.Close()
	registryLock, err := manager.store.LockRegistry()
	if err != nil {
		return RenameResult{}, err
	}
	defer registryLock.Close()

	value, err := manager.store.Load(id)
	if err != nil {
		return RenameResult{}, err
	}
	if value.CommandName == newCommand {
		path, err := manager.store.PayloadPath(newCommand)
		if err != nil {
			return RenameResult{}, err
		}
		return RenameResult{Manifest: value, OldPayloadPath: path, NewPayloadPath: path}, nil
	}
	oldPath, err := manager.store.PayloadPath(value.CommandName)
	if err != nil {
		return RenameResult{}, err
	}
	newPath, err := manager.store.PayloadPath(newCommand)
	if err != nil {
		return RenameResult{}, err
	}
	intact, err := manager.payloadMatches(value)
	if err != nil {
		return RenameResult{}, err
	}
	if !intact {
		return RenameResult{}, errors.New("cannot rename a missing or modified managed payload; repair or relink it first")
	}
	if err := manager.checkCommandCollision(newCommand, newPath, id, &value); err != nil {
		return RenameResult{}, err
	}
	image, err := manager.inspector.Inspect(oldPath)
	if err != nil {
		return RenameResult{}, err
	}
	menuEnabled := manager.config.Desktop.MenuEntry && (value.MenuEntry == nil || *value.MenuEntry)
	shortcutEnabled := manager.config.Desktop.DesktopShortcut && (value.DesktopShortcut == nil || *value.DesktopShortcut)
	plan, err := manager.desktop.Prepare(manager.desktopApp(id, image.Metadata, newPath, value.IconSHA256, image.Architecture), desktop.Options{
		MenuEntry:        menuEnabled,
		DesktopShortcut:  shortcutEnabled,
		RespectOptOut:    manager.config.Desktop.RespectAppImageOptOut,
		ForceIntegration: value.IntegrationOverride,
	})
	if err != nil {
		return RenameResult{}, err
	}
	stage, err := manager.desktop.Stage(plan)
	if err != nil {
		return RenameResult{}, err
	}
	defer stage.Cleanup()
	if err := os.Rename(oldPath, newPath); err != nil {
		return RenameResult{}, fmt.Errorf("rename managed payload: %w", err)
	}
	originalValue := value
	oldCommand := value.CommandName
	value.CommandName = newCommand
	rollbackRename := func(cause error) error {
		// Move the payload back first: if that fails, the manifest must stay
		// on the original command name that still points to the real file.
		payloadErr := os.Rename(newPath, oldPath)
		manifestErr := manager.store.WriteManifest(originalValue)
		syncErr := syncManagedDirectory(filepath.Dir(oldPath))
		return errors.Join(cause, payloadErr, manifestErr, syncErr)
	}
	if err := manager.store.WriteManifest(value); err != nil {
		return RenameResult{}, rollbackRename(fmt.Errorf("write renamed manifest: %w", err))
	}
	if err := syncManagedDirectory(filepath.Dir(oldPath)); err != nil {
		return RenameResult{}, rollbackRename(fmt.Errorf("sync renamed payload for %q: %w", oldCommand, err))
	}
	warnings, integrationErr := manager.desktop.Commit(stage)
	result := RenameResult{
		Manifest:       value,
		OldPayloadPath: oldPath,
		NewPayloadPath: newPath,
		Warnings:       warnings,
	}
	if integrationErr != nil {
		result.IntegrationIncomplete = true
		result.Warnings = append(result.Warnings, "command renamed, but desktop integration is incomplete: "+integrationErr.Error())
	}
	return result, nil
}

func syncManagedDirectory(path string) error {
	directory, err := os.Open(path)
	if err != nil {
		return err
	}
	defer directory.Close()
	return directory.Sync()
}

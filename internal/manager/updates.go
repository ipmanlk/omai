package manager

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"omai/internal/appimage"
	"omai/internal/desktop"
	"omai/internal/manifest"
	"omai/internal/store"
	"omai/internal/update"
)

type UpdateCheck struct {
	ID     string
	Result update.CheckResult
	Err    error
}

type ApplyUpdateResult struct {
	Manifest              manifest.Manifest `json:"manifest"`
	PayloadPath           string            `json:"payloadPath"`
	ControlURL            string            `json:"controlUrl,omitempty"`
	TargetURL             string            `json:"targetUrl,omitempty"`
	Host                  string            `json:"host,omitempty"`
	Bytes                 int64             `json:"bytes"`
	Integrity             string            `json:"integrity,omitempty"`
	IntegrationIncomplete bool              `json:"integrationIncomplete,omitempty"`
	Warnings              []string          `json:"warnings,omitempty"`
}

// CheckUpdates performs network requests only when explicitly called by the
// check-updates or update commands.
func (manager *Manager) CheckUpdates(ctx context.Context, ids ...string) ([]UpdateCheck, error) {
	if len(ids) != 0 {
		results := make([]UpdateCheck, 0, len(ids))
		for _, query := range ids {
			id, err := manager.ResolveID(query)
			if err != nil {
				results = append(results, UpdateCheck{
					ID: query, Result: update.CheckResult{Status: update.StatusFailed}, Err: err,
				})
				continue
			}
			value, err := manager.store.Load(id)
			if err != nil {
				results = append(results, UpdateCheck{
					ID: query, Result: update.CheckResult{Status: update.StatusFailed}, Err: err,
				})
				continue
			}
			results = append(results, manager.checkUpdate(ctx, value))
		}
		return results, nil
	}

	values, err := manager.store.List()
	if err != nil {
		return nil, err
	}
	results := make([]UpdateCheck, 0, len(values))
	for _, value := range values {
		results = append(results, manager.checkUpdate(ctx, value))
	}
	return results, nil
}

func (manager *Manager) checkUpdate(ctx context.Context, value manifest.Manifest) UpdateCheck {
	result := UpdateCheck{ID: value.ID}
	intact, err := manager.payloadMatches(value)
	if err != nil {
		result.Result.Status = update.StatusFailed
		result.Err = err
	} else if !intact {
		result.Result.Status = update.StatusFailed
		result.Err = errors.New("managed payload is missing or differs from its manifest; use relink or repair")
	} else {
		path, pathErr := manager.store.PayloadPath(value.CommandName)
		if pathErr != nil {
			result.Result.Status = update.StatusFailed
			result.Err = pathErr
			return result
		}
		result.Result, result.Err = manager.updates.Check(ctx, path)
	}
	return result
}

// ApplyUpdate downloads, validates, and transactionally replaces one managed
// payload. The CLI obtains explicit user consent before invoking this method.
func (manager *Manager) ApplyUpdate(ctx context.Context, id string) (result ApplyUpdateResult, err error) {
	resolvedID, err := manager.ResolveID(id)
	if err != nil {
		return result, err
	}
	lock, err := manager.store.Lock(resolvedID)
	if err != nil {
		return result, err
	}
	defer func() {
		if closeErr := lock.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()

	value, payloadPath, err := manager.loadUpdateTarget(resolvedID)
	if err != nil {
		return result, err
	}
	check, err := manager.checkUpdateStatus(ctx, value.ID, payloadPath)
	if err != nil {
		return result, err
	}
	if err := manager.checkSpace(manager.store.Root(), check.TargetBytes); err != nil {
		return result, err
	}

	temp, err := manager.store.NewStagingFile()
	if err != nil {
		return result, err
	}
	tempPath := temp.Name()
	if err := temp.Close(); err != nil {
		_ = os.Remove(tempPath)
		return result, fmt.Errorf("close staged update file: %w", err)
	}
	staged := store.StagedPayload{Path: tempPath}
	defer func() { _ = manager.store.DiscardStage(staged) }()

	download, err := manager.updates.Download(ctx, payloadPath, tempPath)
	if err != nil {
		return result, err
	}
	staged, err = manager.store.FinalizeStagedPayload(tempPath)
	if err != nil {
		return result, err
	}
	image, err := manager.validateDownloadedUpdate(staged, download.Bytes, check, value.ID)
	if err != nil {
		return result, err
	}
	plan, integrationStage, err := manager.prepareUpdateIntegration(value, image, payloadPath)
	if err != nil {
		return result, err
	}
	defer integrationStage.Cleanup()

	oldIconName, oldIconHash := value.IconName, value.IconSHA256
	value = manager.updatedManifest(value, image, plan, staged)
	if err := manager.store.Commit(staged, value, true); err != nil {
		return result, err
	}
	result = ApplyUpdateResult{
		Manifest:    value,
		PayloadPath: payloadPath,
		ControlURL:  download.ControlURL,
		TargetURL:   download.TargetURL,
		Host:        download.Host,
		Bytes:       download.Bytes,
		Integrity:   download.Integrity,
		Warnings:    append([]string(nil), plan.Warnings...),
	}
	manager.finishUpdate(&result, value, oldIconName, oldIconHash, image, integrationStage)
	return result, nil
}

func (manager *Manager) loadUpdateTarget(id string) (manifest.Manifest, string, error) {
	value, err := manager.store.Load(id)
	if err != nil {
		return manifest.Manifest{}, "", err
	}
	payloadPath, err := manager.store.PayloadPath(value.CommandName)
	if err != nil {
		return manifest.Manifest{}, "", err
	}
	intact, err := manager.payloadMatches(value)
	if err != nil {
		return manifest.Manifest{}, "", err
	}
	if !intact {
		return manifest.Manifest{}, "", errors.New("managed payload is missing or modified; use `omai relink` before updating")
	}
	return value, payloadPath, nil
}

func (manager *Manager) checkUpdateStatus(ctx context.Context, id, payloadPath string) (update.CheckResult, error) {
	check, err := manager.updates.Check(ctx, payloadPath)
	if err != nil {
		return update.CheckResult{}, err
	}
	switch check.Status {
	case update.StatusAvailable:
		return check, nil
	case update.StatusCurrent:
		return check, fmt.Errorf("app %q is already current", id)
	case update.StatusUnsupported:
		return check, fmt.Errorf("app %q has no supported embedded zsync update source; replace it with a local AppImage", id)
	case update.StatusBlocked:
		return check, fmt.Errorf("app %q has an update source blocked by HTTPS policy", id)
	default:
		return check, fmt.Errorf("app %q update check failed", id)
	}
}

func (manager *Manager) validateDownloadedUpdate(staged store.StagedPayload, downloadedBytes int64,
	check update.CheckResult, expectedID string) (appimage.Image, error) {
	if check.TargetBytes > 0 && downloadedBytes != check.TargetBytes {
		return appimage.Image{}, fmt.Errorf("downloaded update size %d differs from checked size %d", downloadedBytes, check.TargetBytes)
	}
	image, err := manager.inspector.Inspect(staged.Path)
	if err != nil {
		return appimage.Image{}, fmt.Errorf("validate downloaded AppImage: %w", err)
	}
	if identity, reliable := stableIdentity(image.Metadata); reliable && identity.ID != expectedID {
		return appimage.Image{}, fmt.Errorf("update identifies as %q, not installed app %q; current version was kept", identity.ID, expectedID)
	}
	return image, nil
}

func (manager *Manager) prepareUpdateIntegration(value manifest.Manifest, image appimage.Image,
	payloadPath string) (desktop.Plan, *desktop.StagedPlan, error) {
	menuEnabled := manager.config.Desktop.MenuEntry && (value.MenuEntry == nil || *value.MenuEntry)
	shortcutEnabled := manager.config.Desktop.DesktopShortcut && (value.DesktopShortcut == nil || *value.DesktopShortcut)
	plan, err := manager.desktop.Prepare(manager.desktopApp(value.ID, image.Metadata, payloadPath, value.IconSHA256, image.Architecture), desktop.Options{
		MenuEntry:        menuEnabled,
		DesktopShortcut:  shortcutEnabled,
		RespectOptOut:    manager.config.Desktop.RespectAppImageOptOut,
		ForceIntegration: value.IntegrationOverride,
	})
	if err != nil {
		return desktop.Plan{}, nil, err
	}
	stage, err := manager.desktop.Stage(plan)
	if err != nil {
		return desktop.Plan{}, nil, fmt.Errorf("stage update integration: %w", err)
	}
	return plan, stage, nil
}

func (manager *Manager) updatedManifest(value manifest.Manifest, image appimage.Image,
	plan desktop.Plan, staged store.StagedPayload) manifest.Manifest {
	value.DisplayName = sanitizeDisplayName(image.Metadata.DisplayName, value.DisplayName)
	value.Comment = sanitizeComment(image.Metadata.Comment)
	value.Categories = sanitizeCategories(image.Metadata.Categories)
	value.SHA256 = staged.SHA256
	value.Version = sanitizeVersion(optionalString(image.Metadata.Version))
	value.Architecture = string(image.Architecture)
	value.IntegrationOptOut = image.Metadata.IntegrationOptOut
	value.IconName = plan.IconName
	value.IconSHA256 = plan.IconSHA256
	return value
}

func (manager *Manager) finishUpdate(result *ApplyUpdateResult, value manifest.Manifest,
	oldIconName, oldIconHash string, image appimage.Image, stage *desktop.StagedPlan) {
	warnings, integrationErr := manager.desktop.Commit(stage)
	result.Warnings = append(result.Warnings, warnings...)
	if integrationErr != nil {
		result.IntegrationIncomplete = true
		result.Warnings = append(result.Warnings, "update installed, but desktop integration is incomplete: "+integrationErr.Error())
		// The icon is staged last, so a failed integration left the old icon
		// in place. Keep the manifest consistent so repair can retry.
		reverted, revertErr := manager.revertIconMetadata(value, oldIconName, oldIconHash)
		if revertErr != nil {
			result.Warnings = append(result.Warnings, "icon metadata could not be reconciled after incomplete integration: "+revertErr.Error())
		} else {
			result.Manifest = reverted
		}
	}
	if image.Architecture != manager.hostArch {
		result.Warnings = append(result.Warnings,
			fmt.Sprintf("updated image architecture is %s, but this host is %s; it cannot be launched here", image.Architecture, manager.hostArch))
	}
}

func ensureAvailableSpace(path string, required int64) error {
	var stats syscall.Statfs_t
	if err := syscall.Statfs(existingFilesystemPath(path), &stats); err != nil {
		return nil // Filesystems without statfs support still get normal write errors.
	}
	blockSize := uint64(stats.Bsize)
	blocks := uint64(stats.Bavail)
	if blockSize != 0 && blocks > ^uint64(0)/blockSize {
		return nil
	}
	available := blocks * blockSize
	if required < 0 || uint64(required) > available {
		return fmt.Errorf("not enough free space in %q for a %d-byte update", filepath.Clean(path), required)
	}
	return nil
}

package manager

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"time"
	"unicode"

	"golang.org/x/text/unicode/norm"

	"omai/internal/appimage"
	"omai/internal/config"
	"omai/internal/desktop"
	"omai/internal/launcher"
	"omai/internal/manifest"
	"omai/internal/store"
	"omai/internal/update"
)

var ErrReplacementRequired = errors.New("replacement requires confirmation")

type inspector interface {
	Inspect(path string) (appimage.Image, error)
}

type desktopIntegrator interface {
	Prepare(desktop.App, desktop.Options) (desktop.Plan, error)
	Stage(desktop.Plan) (*desktop.StagedPlan, error)
	Commit(*desktop.StagedPlan) ([]string, error)
}

type Manager struct {
	store      *store.Store
	inspector  inspector
	desktop    desktopIntegrator
	runner     launcher.Runner
	updates    update.Provider
	config     config.Config
	hostArch   appimage.Architecture
	now        func() time.Time
	randomRead func([]byte) (int, error)
	checkSpace func(string, int64) error
	fsFlags    func(string) (int64, error)
}

type InstallOptions struct {
	ID               string
	CommandName      string
	Replace          bool
	Copy             *bool
	MenuEntry        *bool
	DesktopShortcut  *bool
	ForceIntegration bool
	identitySource   *manifest.IdentitySource
	skipDuplicate    bool
}

type InstallResult struct {
	Manifest              manifest.Manifest
	PayloadPath           string
	Duplicate             bool
	SourceRemoved         bool
	IntegrationIncomplete bool
	ArchitectureMismatch  bool
	Warnings              []string
}

type InventoryItem struct {
	Manifest              manifest.Manifest `json:"manifest"`
	PayloadPath           string            `json:"payloadPath"`
	PayloadExists         bool              `json:"payloadExists"`
	PayloadIntact         bool              `json:"payloadIntact"`
	RemoteUpdateSupported bool              `json:"remoteUpdateSupported"`
	RemoteUpdateBlocked   bool              `json:"remoteUpdateBlocked"`
}

type Identity struct {
	ID     string
	Source manifest.IdentitySource
}

func New(dataHome, desktopDir string, settings config.Config) (*Manager, error) {
	return newWithAdapters(dataHome, desktopDir, settings, appimageInspector{}, nil)
}

func newWithAdapters(dataHome, desktopDir string, settings config.Config, imageInspector inspector, integrator desktopIntegrator) (*Manager, error) {
	if err := settings.Validate(); err != nil {
		return nil, fmt.Errorf("configure manager: %w", err)
	}
	if imageInspector == nil {
		imageInspector = appimageInspector{}
	}
	if integrator == nil {
		concrete, err := desktop.NewIntegrator(dataHome, desktopDir)
		if err != nil {
			return nil, err
		}
		integrator = concrete
	}
	managedPath := filepath.Join(dataHome, "appimages")
	registry, err := store.New(managedPath)
	if err != nil {
		return nil, err
	}
	return &Manager{
		store:      registry,
		inspector:  imageInspector,
		desktop:    integrator,
		runner:     launcher.System{},
		updates:    update.NewZsyncProvider(nil),
		config:     settings,
		hostArch:   appimage.Architecture(runtime.GOARCH),
		now:        time.Now,
		randomRead: rand.Read,
		checkSpace: ensureAvailableSpace,
		fsFlags:    filesystemMountFlags,
	}, nil
}

type appimageInspector struct{}

func (appimageInspector) Inspect(path string) (appimage.Image, error) {
	return appimage.Inspect(path)
}

type installSource struct {
	path      string
	info      os.FileInfo
	isSymlink bool
	copy      bool
	managedBy string
	image     appimage.Image
	digest    string
}

type installIntegration struct {
	stage              *desktop.StagedPlan
	plan               desktop.Plan
	menuPreference     *bool
	shortcutPreference *bool
	oldIconName        string
	oldIconHash        string
}

func (manager *Manager) Install(source string, options InstallOptions) (result InstallResult, err error) {
	copySource := manager.config.Install.Mode == "copy"
	if options.Copy != nil {
		copySource = *options.Copy
	}
	src, err := manager.prepareInstallSource(source, copySource)
	if err != nil {
		return result, err
	}
	result.ArchitectureMismatch = src.image.Architecture != manager.hostArch
	if result.ArchitectureMismatch {
		result.Warnings = append(result.Warnings,
			fmt.Sprintf("image architecture is %s, but this host is %s; it can be managed but not launched here",
				src.image.Architecture, manager.hostArch))
	}

	manifests, err := manager.store.List()
	if err != nil {
		return result, err
	}
	if owner, err := manager.managedPayloadOwner(manifests, src.path); err != nil {
		return result, err
	} else {
		src.managedBy = owner
	}
	if !options.skipDuplicate {
		if existing, ok := findByDigest(manifests, src.digest); ok {
			intact, checkErr := manager.payloadMatches(existing)
			if checkErr != nil {
				return result, checkErr
			}
			if intact {
				return manager.installDuplicate(src.path, src.info, src.isSymlink, src.copy, src.managedBy,
					src.digest, existing, options, src.image, result)
			}
		}
	}

	identity, restoreSameDigest, err := manager.resolveInstallIdentity(src, options, manifests)
	if err != nil {
		return result, err
	}
	lock, err := manager.store.Lock(identity.ID)
	if err != nil {
		return result, err
	}
	defer func() {
		if closeErr := lock.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()

	manifests, err = manager.store.List()
	if err != nil {
		return result, err
	}
	existing := findManifestByID(manifests, identity.ID)
	if err := manager.checkReplacementConsent(existing, src.digest, identity, options.ID,
		options.Replace, restoreSameDigest); err != nil {
		return result, err
	}
	commandName, err := manager.resolveCommandName(src.image.Metadata.DisplayName, options.CommandName, existing)
	if err != nil {
		return result, err
	}
	payloadPath, err := manager.store.PayloadPath(commandName)
	if err != nil {
		return result, err
	}
	if err := manager.checkCommandCollision(commandName, payloadPath, identity.ID, existing); err != nil {
		return result, err
	}
	if err := manager.checkSpace(manager.store.Root(), src.info.Size()); err != nil {
		return result, err
	}
	if manager.filesystemIsNoExec(manager.store.Root()) {
		result.Warnings = append(result.Warnings,
			fmt.Sprintf("managed store %q is on a noexec filesystem; AppImages there cannot be launched. Move the store to an executable per-user filesystem and reinstall or relink the app", manager.store.Root()))
	}

	staged, err := manager.stageInstallPayload(src)
	if err != nil {
		if staged.Path != "" {
			_ = manager.store.DiscardStage(staged)
		}
		return result, err
	}
	defer func() {
		if discardErr := manager.store.DiscardStage(staged); discardErr != nil {
			err = errors.Join(err, discardErr)
		}
	}()
	integration, err := manager.prepareInstallIntegration(src, identity.ID, payloadPath, existing, options)
	if err != nil {
		return result, err
	}
	defer func() {
		if cleanupErr := integration.stage.Cleanup(); cleanupErr != nil {
			err = errors.Join(err, cleanupErr)
		}
	}()

	value := manager.buildInstallManifest(src, integration, identity, commandName, source, existing, options.ForceIntegration)
	if err := manager.store.Commit(staged, value, existing != nil); err != nil {
		return result, err
	}
	result.Manifest = value
	result.PayloadPath = payloadPath
	manager.finishInstall(src, payloadPath, value, integration, &result)
	return result, nil
}

func (manager *Manager) prepareInstallSource(source string, copySource bool) (installSource, error) {
	var src installSource
	path, info, isSymlink, err := resolveSource(source, copySource)
	if err != nil {
		return src, err
	}
	if isSymlink && !copySource {
		return src, fmt.Errorf("refusing to move symlink input %q; use --copy to keep the link and target", source)
	}
	// Hash before inspection so any change between inspection and staging
	// fails the staged-digest check instead of silently installing different
	// bytes under identity derived from the earlier inspection.
	digest, err := fileDigest(path)
	if err != nil {
		return src, err
	}
	image, err := manager.inspector.Inspect(path)
	if err != nil {
		return src, err
	}
	return installSource{path: path, info: info, isSymlink: isSymlink, copy: copySource, image: image, digest: digest}, nil
}

func (manager *Manager) resolveInstallIdentity(src installSource, options InstallOptions, manifests []manifest.Manifest) (Identity, bool, error) {
	identity, err := deriveIdentity(src.image.Metadata, options.ID, manager.randomRead)
	if err != nil {
		return Identity{}, false, err
	}
	if options.identitySource != nil {
		identity.Source = *options.identitySource
	}
	restoreSameDigest := false
	if options.ID == "" {
		for _, value := range manifests {
			if value.SHA256 == src.digest {
				identity = Identity{ID: value.ID, Source: value.IdentitySource}
				restoreSameDigest = true
				break
			}
		}
	}
	if options.ID == "" && !restoreSameDigest && identity.Source == manifest.IdentityGenerated {
		// A generated ID is different on every import, so an install that
		// looks like a replacement would otherwise create a second app or
		// collide with the old command name. Require the stable ID.
		if options.Replace {
			return Identity{}, false, errors.New("replacing an app with a missing or ambiguous identity requires an explicit --id")
		}
		slug := generatedIDSlug(identity.ID)
		for _, value := range manifests {
			if value.IdentitySource == manifest.IdentityGenerated && generatedIDSlug(value.ID) == slug {
				return Identity{}, false, fmt.Errorf("app %q has a generated ID; use --id %s to replace it or --command to import a separate app",
					value.ID, value.ID)
			}
		}
	}
	return identity, restoreSameDigest, nil
}

func findManifestByID(manifests []manifest.Manifest, id string) *manifest.Manifest {
	for index := range manifests {
		if manifests[index].ID == id {
			value := manifests[index]
			return &value
		}
	}
	return nil
}

func (manager *Manager) checkReplacementConsent(existing *manifest.Manifest, digest string,
	identity Identity, explicitID string, replace, restoreSameDigest bool) error {
	if existing != nil && existing.SHA256 != digest && !replace {
		return fmt.Errorf("%w: app ID %q is already installed with different bytes; use --replace to consent",
			ErrReplacementRequired, identity.ID)
	}
	if existing != nil && existing.IdentitySource == manifest.IdentityGenerated && explicitID == "" && !restoreSameDigest {
		return errors.New("replacing an app with ambiguous identity requires an explicit --id")
	}
	return nil
}

func (manager *Manager) stageInstallPayload(src installSource) (store.StagedPayload, error) {
	input, err := os.Open(src.path)
	if err != nil {
		return store.StagedPayload{}, fmt.Errorf("open AppImage %q for import: %w", src.path, err)
	}
	staged, stageErr := manager.store.StagePayload(input)
	closeErr := input.Close()
	if err := errors.Join(stageErr, closeErr); err != nil {
		return store.StagedPayload{}, err
	}
	if staged.SHA256 != src.digest {
		return staged, errors.New("source changed while it was being imported")
	}
	stagedImage, err := manager.inspector.Inspect(staged.Path)
	if err != nil {
		return staged, fmt.Errorf("validate staged AppImage: %w", err)
	}
	if !sameInspectedImage(src.image, stagedImage, src.path, staged.Path) {
		return staged, errors.New("staged AppImage metadata differs from the inspected source")
	}
	return staged, nil
}

func sameInspectedImage(first, second appimage.Image, firstPath, secondPath string) bool {
	if first.Type != second.Type ||
		first.Architecture != second.Architecture ||
		first.Size != second.Size ||
		first.SquashFSOffset != second.SquashFSOffset ||
		first.UpdateInformation != second.UpdateInformation {
		return false
	}
	firstMetadata := first.Metadata
	secondMetadata := second.Metadata
	if firstMetadata.DisplayName != secondMetadata.DisplayName {
		// The fallback display name is the source filename, so it necessarily
		// differs for the staging file. Embedded names must still agree.
		if firstMetadata.DisplayName != imageBaseName(firstPath) ||
			secondMetadata.DisplayName != imageBaseName(secondPath) {
			return false
		}
	}
	firstMetadata.DisplayName = ""
	secondMetadata.DisplayName = ""
	return reflect.DeepEqual(firstMetadata, secondMetadata)
}

func imageBaseName(value string) string {
	return path.Base(strings.ReplaceAll(value, `\`, "/"))
}

func (manager *Manager) prepareInstallIntegration(src installSource, id, payloadPath string,
	existing *manifest.Manifest, options InstallOptions) (installIntegration, error) {
	var integration installIntegration
	integration.menuPreference = preference(options.MenuEntry, existingPreference(existing, true))
	integration.shortcutPreference = preference(options.DesktopShortcut, existingPreference(existing, false))
	menuEnabled := manager.config.Desktop.MenuEntry &&
		(integration.menuPreference == nil || *integration.menuPreference)
	shortcutEnabled := manager.config.Desktop.DesktopShortcut &&
		(integration.shortcutPreference == nil || *integration.shortcutPreference)
	if existing != nil {
		integration.oldIconName = existing.IconName
		integration.oldIconHash = existing.IconSHA256
	}
	app := manager.desktopApp(id, src.image.Metadata, payloadPath, integration.oldIconHash, src.image.Architecture)
	plan, err := manager.desktop.Prepare(app, desktop.Options{
		MenuEntry:        menuEnabled,
		DesktopShortcut:  shortcutEnabled,
		RespectOptOut:    manager.config.Desktop.RespectAppImageOptOut,
		ForceIntegration: options.ForceIntegration,
	})
	if err != nil {
		return integration, fmt.Errorf("prepare desktop integration: %w", err)
	}
	stage, err := manager.desktop.Stage(plan)
	if err != nil {
		return integration, fmt.Errorf("stage desktop integration: %w", err)
	}
	integration.plan = plan
	integration.stage = stage
	return integration, nil
}

func (manager *Manager) buildInstallManifest(src installSource, integration installIntegration,
	identity Identity, commandName, sourcePath string, existing *manifest.Manifest,
	forceIntegration bool) manifest.Manifest {
	installedAt := manager.now().UTC()
	integrationOverride := forceIntegration
	if existing != nil {
		installedAt = existing.InstalledAt
		if existing.IntegrationOverride {
			integrationOverride = true
		}
	}
	return manifest.Manifest{
		SchemaVersion:       manifest.SchemaVersion,
		ID:                  identity.ID,
		DisplayName:         sanitizeDisplayName(src.image.Metadata.DisplayName, filepath.Base(sourcePath)),
		Comment:             sanitizeComment(src.image.Metadata.Comment),
		Categories:          sanitizeCategories(src.image.Metadata.Categories),
		CommandName:         commandName,
		SHA256:              src.digest,
		InstalledAt:         installedAt,
		IdentitySource:      identity.Source,
		DesktopEntry:        "omai-" + identity.ID + ".desktop",
		IconName:            integration.plan.IconName,
		IconSHA256:          integration.plan.IconSHA256,
		IntegrationOptOut:   src.image.Metadata.IntegrationOptOut,
		IntegrationOverride: integrationOverride,
		MenuEntry:           integration.menuPreference,
		DesktopShortcut:     integration.shortcutPreference,
		Architecture:        string(src.image.Architecture),
		Version:             sanitizeVersion(optionalString(src.image.Metadata.Version)),
	}
}

func (manager *Manager) finishInstall(src installSource, payloadPath string, value manifest.Manifest,
	integration installIntegration, result *InstallResult) {
	warnings, integrationErr := manager.desktop.Commit(integration.stage)
	result.Warnings = append(result.Warnings, warnings...)
	if integrationErr != nil {
		result.IntegrationIncomplete = true
		result.Warnings = append(result.Warnings, "payload installed, but desktop integration is incomplete: "+integrationErr.Error())
		// The icon is the last staged integration output, so any failure here
		// means the old icon (if any) is still on disk. Keep the manifest's
		// icon fields in sync so repair can reconcile them later.
		reverted, revertErr := manager.revertIconMetadata(value, integration.oldIconName, integration.oldIconHash)
		if revertErr != nil {
			result.Warnings = append(result.Warnings, "icon metadata could not be reconciled after incomplete integration: "+revertErr.Error())
		} else {
			result.Manifest = reverted
		}
		return
	}
	if src.copy {
		return
	}
	if src.managedBy != "" && src.managedBy != value.ID {
		result.Warnings = append(result.Warnings,
			fmt.Sprintf("source remains because it is the managed payload for app %q", src.managedBy))
		return
	}
	if err := removeSourceIfUnchanged(src.path, src.info, src.digest); err != nil {
		result.Warnings = append(result.Warnings, "installation succeeded but the source remains: "+err.Error())
	} else if !samePath(src.path, payloadPath) {
		result.SourceRemoved = true
	}
}

func (manager *Manager) installDuplicate(
	sourcePath string,
	sourceInfo os.FileInfo,
	sourceIsSymlink bool,
	copySource bool,
	sourceManagedBy string,
	sourceDigest string,
	value manifest.Manifest,
	options InstallOptions,
	image appimage.Image,
	result InstallResult,
) (InstallResult, error) {
	lock, err := manager.store.Lock(value.ID)
	if err != nil {
		return result, err
	}
	defer lock.Close()

	current, err := manager.store.Load(value.ID)
	if err != nil {
		return result, fmt.Errorf("reload duplicate app %q: %w", value.ID, err)
	}
	if current.SHA256 != sourceDigest {
		return result, fmt.Errorf("app %q changed while the duplicate import was prepared; retry the operation", value.ID)
	}
	intact, err := manager.payloadMatches(current)
	if err != nil {
		return result, err
	}
	if !intact {
		return result, fmt.Errorf("managed payload for %q changed while the duplicate import was prepared; retry the operation", value.ID)
	}
	value = current
	if options.ID != "" && options.ID != value.ID {
		return result, fmt.Errorf("these bytes are already managed as app %q, not %q", value.ID, options.ID)
	}
	if options.CommandName != "" && options.CommandName != value.CommandName {
		return result, fmt.Errorf("these bytes are already managed under command %q; use the rename command to change it", value.CommandName)
	}
	if options.Replace && options.ID == "" && value.IdentitySource == manifest.IdentityGenerated {
		return result, errors.New("replacing an app with a missing or ambiguous identity requires an explicit --id")
	}

	if options.MenuEntry != nil || options.DesktopShortcut != nil || options.ForceIntegration {
		value.MenuEntry = preference(options.MenuEntry, value.MenuEntry)
		value.DesktopShortcut = preference(options.DesktopShortcut, value.DesktopShortcut)
		payloadPath, err := manager.store.PayloadPath(value.CommandName)
		if err != nil {
			return result, err
		}
		desktopApp := manager.desktopApp(value.ID, image.Metadata, payloadPath, value.IconSHA256, image.Architecture)
		menuEnabled := manager.config.Desktop.MenuEntry && (value.MenuEntry == nil || *value.MenuEntry)
		shortcutEnabled := manager.config.Desktop.DesktopShortcut && (value.DesktopShortcut == nil || *value.DesktopShortcut)
		plan, err := manager.desktop.Prepare(desktopApp, desktop.Options{
			MenuEntry:        menuEnabled,
			DesktopShortcut:  shortcutEnabled,
			RespectOptOut:    manager.config.Desktop.RespectAppImageOptOut,
			ForceIntegration: options.ForceIntegration || value.IntegrationOverride,
		})
		if err != nil {
			return result, err
		}
		value.IntegrationOptOut = image.Metadata.IntegrationOptOut
		if options.ForceIntegration {
			value.IntegrationOverride = true
		}
		stage, err := manager.desktop.Stage(plan)
		if err != nil {
			return result, err
		}
		defer stage.Cleanup()
		warnings, integrationErr := manager.desktop.Commit(stage)
		result.Warnings = append(result.Warnings, warnings...)
		if integrationErr != nil {
			result.IntegrationIncomplete = true
			result.Warnings = append(result.Warnings, "desktop integration is incomplete: "+integrationErr.Error())
			// The icon is the last staged output, so a failed commit leaves the
			// previous icon in place. Keep the manifest pointing at it.
		} else {
			value.IconName = plan.IconName
			value.IconSHA256 = plan.IconSHA256
		}
		if err := manager.store.WriteManifest(value); err != nil {
			result.IntegrationIncomplete = true
			result.Warnings = append(result.Warnings, "desktop preference changed, but its manifest could not be saved: "+err.Error())
		}
	}
	result.Manifest = value
	result.PayloadPath, err = manager.store.PayloadPath(value.CommandName)
	if err != nil {
		return result, err
	}
	result.Duplicate = true
	if sourceManagedBy != "" && sourceManagedBy != value.ID {
		result.Warnings = append(result.Warnings,
			fmt.Sprintf("source remains because it is the managed payload for app %q", sourceManagedBy))
		return result, nil
	}
	if !result.IntegrationIncomplete && !copySource && !sourceIsSymlink && !samePath(sourcePath, result.PayloadPath) {
		if err := removeSourceIfUnchanged(sourcePath, sourceInfo, value.SHA256); err != nil {
			result.Warnings = append(result.Warnings, "identical image is already managed but the duplicate source remains: "+err.Error())
		} else {
			result.SourceRemoved = true
		}
	}
	return result, nil
}

func (manager *Manager) revertIconMetadata(value manifest.Manifest, name, digest string) (manifest.Manifest, error) {
	reverted := value
	reverted.IconName = name
	reverted.IconSHA256 = digest
	if err := manager.store.WriteManifest(reverted); err != nil {
		return value, err
	}
	return reverted, nil
}

func (manager *Manager) List() ([]InventoryItem, error) {
	manifests, err := manager.store.List()
	if err != nil {
		return nil, err
	}
	result := make([]InventoryItem, 0, len(manifests))
	for _, value := range manifests {
		payloadPath, err := manager.store.PayloadPath(value.CommandName)
		if err != nil {
			return nil, err
		}
		item := InventoryItem{Manifest: value, PayloadPath: payloadPath}
		info, err := os.Lstat(payloadPath)
		if err == nil {
			item.PayloadExists = true
			if info.Mode().IsRegular() {
				item.PayloadIntact, err = manager.payloadMatches(value)
				if err != nil {
					return nil, err
				}
			}
			if info.Mode().IsRegular() && item.PayloadIntact {
				image, inspectErr := manager.inspector.Inspect(payloadPath)
				if inspectErr == nil {
					item.RemoteUpdateSupported, item.RemoteUpdateBlocked = update.UpdateSupport(image.UpdateInformation)
				}
			}
		} else if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("inspect managed payload %q: %w", payloadPath, err)
		}
		result = append(result, item)
	}
	return result, nil
}

func (manager *Manager) Info(id string) (InventoryItem, error) {
	resolvedID, err := manager.ResolveID(id)
	if err != nil {
		return InventoryItem{}, err
	}
	id = resolvedID
	value, err := manager.store.Load(id)
	if err != nil {
		return InventoryItem{}, err
	}
	payloadPath, err := manager.store.PayloadPath(value.CommandName)
	if err != nil {
		return InventoryItem{}, err
	}
	item := InventoryItem{Manifest: value, PayloadPath: payloadPath}
	info, err := os.Lstat(payloadPath)
	if errors.Is(err, os.ErrNotExist) {
		return item, nil
	}
	if err != nil {
		return InventoryItem{}, fmt.Errorf("inspect managed payload %q: %w", payloadPath, err)
	}
	if !info.Mode().IsRegular() {
		item.PayloadExists = true
		return item, nil
	}
	item.PayloadExists = true
	item.PayloadIntact, err = manager.payloadMatches(value)
	if err != nil {
		return InventoryItem{}, err
	}
	if !item.PayloadIntact {
		return item, nil
	}
	image, err := manager.inspector.Inspect(payloadPath)
	if err != nil {
		return InventoryItem{}, err
	}
	item.RemoteUpdateSupported, item.RemoteUpdateBlocked = update.UpdateSupport(image.UpdateInformation)
	return item, nil
}

// ResolveID accepts either a stable ID or an installed command name.
func (manager *Manager) ResolveID(query string) (string, error) {
	if manifest.ValidAppID(query) {
		if _, err := manager.store.Load(query); err == nil {
			return query, nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
	}
	values, err := manager.store.List()
	if err != nil {
		return "", err
	}
	for _, value := range values {
		if value.CommandName == query {
			return value.ID, nil
		}
	}
	return "", fmt.Errorf("no managed app has ID or command name %q", query)
}

// StoreRoot returns the flat per-user payload directory.
func (manager *Manager) StoreRoot() string {
	return manager.store.Root()
}

// InstallMode returns the effective source-import mode.
func (manager *Manager) InstallMode() string {
	return manager.config.Install.Mode
}

// ValidateLaunchArchitecture rejects an image that cannot run on this host.
func (manager *Manager) ValidateLaunchArchitecture(architecture appimage.Architecture) error {
	return manager.checkLaunchArchitecture(architecture)
}

func (manager *Manager) payloadMatches(value manifest.Manifest) (bool, error) {
	path, err := manager.store.PayloadPath(value.CommandName)
	if err != nil {
		return false, err
	}
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("inspect managed payload %q: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return false, fmt.Errorf("managed payload %q is not a regular file", path)
	}
	actual, err := fileDigest(path)
	if err != nil {
		return false, err
	}
	return actual == value.SHA256, nil
}

func (manager *Manager) desktopApp(
	id string,
	metadata appimage.Metadata,
	payloadPath, previousIconHash string,
	architecture appimage.Architecture,
) desktop.App {
	return desktop.App{
		Entry: desktop.Entry{
			ID:           id,
			DisplayName:  sanitizeDisplayName(metadata.DisplayName, "AppImage"),
			Comment:      sanitizeComment(metadata.Comment),
			Categories:   append([]string(nil), metadata.Categories...),
			CommandPath:  payloadPath,
			AppImageName: sanitizeComment(metadata.XAppImageName),
			Version:      sanitizedVersionString(metadata.Version),
			Architecture: string(architecture),
			IconName:     metadata.IconName,
			Terminal:     metadata.Terminal,
		},
		IconData:           metadata.IconData,
		PublisherOptOut:    metadata.IntegrationOptOut,
		PreviousIconSHA256: previousIconHash,
	}
}

// stableIdentity returns the reliable identity embedded in an image, if any.
// Both installation and update validation use it so they can never disagree
// about which app an image represents.
func stableIdentity(metadata appimage.Metadata) (Identity, bool) {
	if manifest.ValidAppID(metadata.AppStreamID) {
		return Identity{ID: metadata.AppStreamID, Source: manifest.IdentityAppStream}, true
	}
	if manifest.ValidAppID(metadata.XAppImageName) && strings.Contains(metadata.XAppImageName, ".") {
		return Identity{ID: metadata.XAppImageName, Source: manifest.IdentityXAppImage}, true
	}
	if manifest.ValidAppID(metadata.DesktopFileID) {
		return Identity{ID: metadata.DesktopFileID, Source: manifest.IdentityDesktop}, true
	}
	return Identity{}, false
}

func deriveIdentity(metadata appimage.Metadata, explicit string, randomRead func([]byte) (int, error)) (Identity, error) {
	if explicit != "" {
		if !manifest.ValidAppID(explicit) {
			return Identity{}, fmt.Errorf("invalid explicit app ID %q", explicit)
		}
		return Identity{ID: explicit, Source: manifest.IdentityUser}, nil
	}
	if identity, reliable := stableIdentity(metadata); reliable {
		return identity, nil
	}
	slug := commandSlug(metadata.DisplayName)
	if slug == "" {
		slug = "app"
	}
	if len(slug) > 32 {
		slug = strings.TrimRight(slug[:32], "-_")
	}
	random := make([]byte, 16)
	if randomRead == nil {
		randomRead = rand.Read
	}
	if _, err := randomRead(random); err != nil {
		return Identity{}, fmt.Errorf("generate local app ID: %w", err)
	}
	return Identity{
		ID:     "local." + slug + "." + hex.EncodeToString(random),
		Source: manifest.IdentityGenerated,
	}, nil
}

func generatedIDSlug(id string) string {
	if !strings.HasPrefix(id, "local.") {
		return ""
	}
	rest := strings.TrimPrefix(id, "local.")
	index := strings.LastIndex(rest, ".")
	if index <= 0 {
		return ""
	}
	return rest[:index]
}

func commandSlug(value string) string {
	var output strings.Builder
	separator := false
	value = norm.NFD.String(strings.ToLower(trimAppImageSuffix(value)))
	for _, character := range value {
		if unicode.Is(unicode.Mn, character) {
			continue
		}
		if character >= 'a' && character <= 'z' || character >= '0' && character <= '9' {
			if separator && output.Len() > 0 && output.Len() < 64 {
				output.WriteByte('-')
			}
			separator = false
			if output.Len() < 64 {
				output.WriteRune(character)
			}
		} else if character == '_' || character == '-' {
			if output.Len() > 0 && output.Len() < 64 {
				separator = true
			}
		} else if unicode.IsLetter(character) || unicode.IsDigit(character) || unicode.IsSpace(character) {
			if output.Len() > 0 && output.Len() < 64 {
				separator = true
			}
		} else if output.Len() > 0 && output.Len() < 64 {
			separator = true
		}
	}
	return strings.Trim(output.String(), "-_")
}

func (manager *Manager) resolveCommandName(displayName, requested string, existing *manifest.Manifest) (string, error) {
	if existing != nil {
		if requested != "" && requested != existing.CommandName {
			return "", fmt.Errorf("app %q already uses command name %q; use `omai rename` to change it", existing.ID, existing.CommandName)
		}
		return existing.CommandName, nil
	}
	if requested != "" {
		if !manifest.ValidCommandName(requested) || isReservedCommand(requested) {
			return "", fmt.Errorf("invalid or reserved command name %q", requested)
		}
		return requested, nil
	}
	name := commandSlug(displayName)
	if name == "" {
		name = "app"
	}
	if len(name) > 64 {
		name = strings.TrimRight(name[:64], "-_")
	}
	if isReservedCommand(name) {
		return "", fmt.Errorf("derived command name %q is a shell keyword or builtin; choose another with --command", name)
	}
	return name, nil
}

func (manager *Manager) checkCommandCollision(commandName, payloadPath, id string, existing *manifest.Manifest) error {
	manifests, err := manager.store.List()
	if err != nil {
		return err
	}
	for _, value := range manifests {
		if value.CommandName == commandName && value.ID != id {
			return fmt.Errorf("command name %q is already used by app %q", commandName, value.ID)
		}
	}
	if info, err := os.Lstat(payloadPath); err == nil {
		owned := existing != nil && existing.CommandName == commandName
		if !owned || !info.Mode().IsRegular() {
			return fmt.Errorf("command path %q already exists and is not owned by this app", payloadPath)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect command path %q: %w", payloadPath, err)
	}
	if found, err := exec.LookPath(commandName); err == nil {
		if existing != nil && existing.CommandName == commandName {
			// A failure to resolve either path leaves an empty string; the
			// guard below requires a non-empty managed path, so an
			// unresolvable path can never be mistaken for this app.
			managed, _ := filepath.EvalSymlinks(payloadPath)
			foundPath, _ := filepath.EvalSymlinks(found)
			if managed != "" && managed == foundPath {
				return nil
			}
		}
		return fmt.Errorf("command name %q would shadow existing command %q; choose another with --command", commandName, found)
	}
	return nil
}

func findByDigest(values []manifest.Manifest, digest string) (manifest.Manifest, bool) {
	for _, value := range values {
		if value.SHA256 == digest {
			return value, true
		}
	}
	return manifest.Manifest{}, false
}

// managedPayloadOwner returns the app that owns path, if any. Move-mode
// imports must never delete another app's payload as if it were the source.
func (manager *Manager) managedPayloadOwner(values []manifest.Manifest, path string) (string, error) {
	for _, value := range values {
		payloadPath, err := manager.store.PayloadPath(value.CommandName)
		if err != nil {
			return "", err
		}
		if samePath(path, payloadPath) {
			return value.ID, nil
		}
	}
	return "", nil
}

func preference(requested, previous *bool) *bool {
	if requested != nil {
		value := *requested
		return &value
	}
	if previous == nil {
		return nil
	}
	value := *previous
	return &value
}

func existingPreference(value *manifest.Manifest, menu bool) *bool {
	if value == nil {
		return nil
	}
	if menu {
		return value.MenuEntry
	}
	return value.DesktopShortcut
}

func optionalString(value string) *string {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	copy := value
	return &copy
}

func sanitizeVersion(value *string) *string {
	if value == nil {
		return nil
	}
	return optionalString(sanitizePresentationText(*value, 256, false))
}

func sanitizedVersionString(value string) string {
	sanitized := sanitizeVersion(optionalString(value))
	if sanitized == nil {
		return ""
	}
	return *sanitized
}

func sanitizeCategories(values []string) []string {
	return manifest.SanitizeCategories(values)
}

func sanitizeDisplayName(value, fallback string) string {
	result := sanitizePresentationText(value, 512, false)
	if result == "" {
		result = sanitizePresentationText(fallback, 512, false)
	}
	if result == "" {
		result = "AppImage"
	}
	return result
}

func sanitizeComment(value string) string {
	return sanitizePresentationText(value, 512, true)
}

// sanitizePresentationText removes control characters, bounds the encoded
// size, and trims surrounding whitespace. Comments may retain tabs because
// desktop-entry rendering escapes them; names and versions may not.
func sanitizePresentationText(value string, maxBytes int, allowTab bool) string {
	var output strings.Builder
	for _, character := range value {
		if unicode.IsControl(character) && !(allowTab && character == '\t') {
			continue
		}
		encoded := string(character)
		if output.Len()+len(encoded) > maxBytes {
			break
		}
		output.WriteString(encoded)
	}
	return strings.TrimSpace(output.String())
}

func resolveSource(source string, allowSymlink bool) (string, os.FileInfo, bool, error) {
	if source == "" {
		return "", nil, false, errors.New("AppImage source path is empty")
	}
	absolute, err := filepath.Abs(source)
	if err != nil {
		return "", nil, false, fmt.Errorf("resolve source path %q: %w", source, err)
	}
	linkInfo, err := os.Lstat(absolute)
	if err != nil {
		return "", nil, false, fmt.Errorf("inspect source %q: %w", source, err)
	}
	isSymlink := linkInfo.Mode()&os.ModeSymlink != 0
	if isSymlink && !allowSymlink {
		return absolute, linkInfo, true, nil
	}
	resolved, err := filepath.EvalSymlinks(absolute)
	if err != nil {
		return "", nil, isSymlink, fmt.Errorf("resolve source symlink %q: %w", source, err)
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", nil, isSymlink, fmt.Errorf("stat source %q: %w", source, err)
	}
	if !info.Mode().IsRegular() {
		return "", nil, isSymlink, fmt.Errorf("AppImage source %q is not a regular file", source)
	}
	return resolved, info, isSymlink, nil
}

func fileDigest(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("open file %q for hashing: %w", path, err)
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", fmt.Errorf("hash file %q: %w", path, err)
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func removeSourceIfUnchanged(path string, initial os.FileInfo, expectedDigest string) error {
	current, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("recheck source: %w", err)
	}
	if current.Mode()&os.ModeSymlink != 0 || !os.SameFile(initial, current) {
		return errors.New("source path no longer identifies the inspected file")
	}
	actualDigest, err := fileDigest(path)
	if err != nil {
		return err
	}
	if actualDigest != expectedDigest {
		return errors.New("source bytes changed after inspection")
	}
	if err := os.Remove(path); err != nil {
		return fmt.Errorf("remove source file: %w", err)
	}
	return nil
}

func samePath(first, second string) bool {
	firstResolved, firstErr := filepath.EvalSymlinks(first)
	secondResolved, secondErr := filepath.EvalSymlinks(second)
	return firstErr == nil && secondErr == nil && firstResolved == secondResolved
}

func isReservedCommand(value string) bool {
	switch value {
	case "if", "then", "else", "elif", "fi", "case", "esac", "for", "while", "until",
		"do", "done", "in", "function", "select", "time", "coproc", "source", "return",
		"break", "continue", "shift", "exit", "exec", "eval", "set", "unset", "export",
		"readonly", "local", "declare", "typeset", "alias", "unalias", "trap", "test",
		"true", "false", "echo", "printf", "cd", "pwd", "command", "builtin", "and",
		"abbr", "begin", "block", "end", "not", "or", "switch", "jobs", "kill", "help",
		"history", "fc", "getopts", "read", "wait", "type", "hash", "enable", "times",
		"dirs", "pushd", "popd", "let", "readarray", "mapfile", "umask", "ulimit",
		// OMAI's own command names; sourcing init must not shadow them.
		"omai", "install", "open", "open-handler", "list", "info", "check-updates",
		"update", "remove", "relink", "repair", "rename", "init", "config", "version":
		return true
	default:
		return false
	}
}

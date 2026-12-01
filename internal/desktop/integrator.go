package desktop

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"omai/internal/icon"
	"omai/internal/manifest"
)

const (
	menuFileMode       = 0o644
	iconFileMode       = 0o644
	shortcutFileMode   = 0o755
	maxDesktopFileSize = 128 << 10
	maxIconFileSize    = 1 << 20
)

type Integrator struct {
	dataHome     string
	applications string
	icons        string
	desktopDir   string
	resolvedData string
	dataMu       sync.Mutex
}

type App struct {
	Entry              Entry
	IconData           []byte
	PublisherOptOut    bool
	PreviousIconSHA256 string
}

type Options struct {
	MenuEntry        bool
	DesktopShortcut  bool
	RespectOptOut    bool
	ForceIntegration bool
}

type ownership string

const (
	ownershipDesktop ownership = "desktop"
	ownershipIcon    ownership = "icon"
)

type Change struct {
	Path           string
	Contents       []byte
	Mode           os.FileMode
	PreviousSHA256 string
	Ownership      ownership
	Remove         bool
}

type Plan struct {
	AppID             string
	Changes           []Change
	Warnings          []string
	IntegrationOptOut bool
	IconName          string
	IconSHA256        string
}

type StagedPlan struct {
	plan    Plan
	staged  map[int]string
	cleaned bool
}

func NewIntegrator(dataHome, desktopDir string) (*Integrator, error) {
	if !filepath.IsAbs(dataHome) {
		return nil, fmt.Errorf("xdg data home must be absolute, got %q", dataHome)
	}
	if desktopDir != "" && !filepath.IsAbs(desktopDir) {
		return nil, fmt.Errorf("desktop directory must be absolute, got %q", desktopDir)
	}
	dataHome = filepath.Clean(dataHome)
	if desktopDir != "" {
		desktopDir = filepath.Clean(desktopDir)
	}
	return &Integrator{
		dataHome:     dataHome,
		applications: filepath.Join(dataHome, "applications"),
		icons:        filepath.Join(dataHome, "icons", "hicolor", "128x128", "apps"),
		desktopDir:   desktopDir,
	}, nil
}

// Prepare calculates owned integration outputs but does not mutate the
// filesystem. Stage must succeed before the managed payload is committed;
// Commit is intentionally separate so callers can preserve a valid install
// when optional integration fails.
func (integrator *Integrator) Prepare(app App, options Options) (Plan, error) {
	if !manifest.ValidAppID(app.Entry.ID) {
		return Plan{}, fmt.Errorf("invalid app ID %q", app.Entry.ID)
	}
	plan := Plan{AppID: app.Entry.ID}
	menuEnabled := options.MenuEntry
	shortcutEnabled := options.DesktopShortcut
	if app.PublisherOptOut && options.RespectOptOut && !options.ForceIntegration {
		menuEnabled = false
		shortcutEnabled = false
		plan.IntegrationOptOut = true
		plan.Warnings = append(plan.Warnings, "publisher desktop-integration opt-out was respected")
	}

	entry := app.Entry
	entry.IconName = genericIcon
	iconPath := filepath.Join(integrator.icons, "omai-"+app.Entry.ID+".png")
	anyLauncher := menuEnabled || shortcutEnabled
	var iconChange *Change
	if anyLauncher && len(app.IconData) != 0 {
		if !validIconPNG(app.IconData) {
			return Plan{}, errors.New("embedded application icon is not a valid bounded PNG")
		}
		entry.IconName = "omai-" + app.Entry.ID
		plan.IconName = entry.IconName
		plan.IconSHA256 = digest(app.IconData)
		change := Change{
			Path:           iconPath,
			Contents:       append([]byte(nil), app.IconData...),
			Mode:           iconFileMode,
			PreviousSHA256: app.PreviousIconSHA256,
			Ownership:      ownershipIcon,
		}
		iconChange = &change
	} else {
		plan.IconName = genericIcon
		if app.PreviousIconSHA256 != "" {
			change := Change{
				Path:           iconPath,
				PreviousSHA256: app.PreviousIconSHA256,
				Ownership:      ownershipIcon,
				Remove:         true,
			}
			iconChange = &change
		}
	}

	desktopName := "omai-" + app.Entry.ID + ".desktop"
	entryBytes, err := RenderEntry(entry)
	if err != nil {
		return Plan{}, err
	}
	menuPath := filepath.Join(integrator.applications, desktopName)
	if menuEnabled {
		plan.Changes = append(plan.Changes, Change{
			Path:      menuPath,
			Contents:  entryBytes,
			Mode:      menuFileMode,
			Ownership: ownershipDesktop,
		})
	} else {
		plan.Changes = append(plan.Changes, Change{
			Path:      menuPath,
			Ownership: ownershipDesktop,
			Remove:    true,
		})
	}

	if integrator.desktopDir == "" {
		if shortcutEnabled {
			plan.Warnings = append(plan.Warnings, "Desktop folder could not be resolved; no Desktop shortcut was prepared")
		}
	} else {
		shortcutPath := filepath.Join(integrator.desktopDir, desktopName)
		desktopInfo, desktopErr := os.Stat(integrator.desktopDir)
		if desktopErr != nil || !desktopInfo.IsDir() {
			if shortcutEnabled {
				plan.Warnings = append(plan.Warnings, "Desktop folder is unavailable; no Desktop shortcut was prepared")
			}
		} else if shortcutEnabled {
			plan.Changes = append(plan.Changes, Change{
				Path:      shortcutPath,
				Contents:  entryBytes,
				Mode:      shortcutFileMode,
				Ownership: ownershipDesktop,
			})
		} else {
			plan.Changes = append(plan.Changes, Change{
				Path:      shortcutPath,
				Ownership: ownershipDesktop,
				Remove:    true,
			})
		}
	}
	if iconChange != nil {
		plan.Changes = append(plan.Changes, *iconChange)
	}
	return plan, nil
}

func (integrator *Integrator) Stage(plan Plan) (*StagedPlan, error) {
	if !manifest.ValidAppID(plan.AppID) {
		return nil, fmt.Errorf("invalid integration plan app ID %q", plan.AppID)
	}
	staged := &StagedPlan{plan: plan, staged: make(map[int]string)}
	for index, change := range plan.Changes {
		if err := integrator.ensureChangePath(change.Path); err != nil {
			_ = staged.Cleanup()
			return nil, err
		}
		if change.Remove {
			continue
		}
		if err := verifyChangeTarget(change, plan.AppID); err != nil {
			_ = staged.Cleanup()
			return nil, err
		}
		file, err := os.CreateTemp(filepath.Dir(change.Path), ".omai-stage-*.tmp")
		if err != nil {
			_ = staged.Cleanup()
			return nil, fmt.Errorf("stage integration output for %q: %w", change.Path, err)
		}
		tempPath := file.Name()
		if err := file.Chmod(change.Mode); err != nil {
			_ = file.Close()
			_ = os.Remove(tempPath)
			_ = staged.Cleanup()
			return nil, fmt.Errorf("set staged integration permissions for %q: %w", change.Path, err)
		}
		if _, err := file.Write(change.Contents); err != nil {
			_ = file.Close()
			_ = os.Remove(tempPath)
			_ = staged.Cleanup()
			return nil, fmt.Errorf("write staged integration output for %q: %w", change.Path, err)
		}
		if err := file.Sync(); err != nil {
			_ = file.Close()
			_ = os.Remove(tempPath)
			_ = staged.Cleanup()
			return nil, fmt.Errorf("sync staged integration output for %q: %w", change.Path, err)
		}
		if err := file.Close(); err != nil {
			_ = os.Remove(tempPath)
			_ = staged.Cleanup()
			return nil, fmt.Errorf("close staged integration output for %q: %w", change.Path, err)
		}
		staged.staged[index] = tempPath
	}
	return staged, nil
}

func (integrator *Integrator) Commit(staged *StagedPlan) ([]string, error) {
	if staged == nil || staged.cleaned {
		return nil, errors.New("integration stage is absent or already cleaned")
	}
	warnings := append([]string(nil), staged.plan.Warnings...)
	for index, change := range staged.plan.Changes {
		if err := integrator.ensureChangePath(change.Path); err != nil {
			return warnings, err
		}
		if change.Remove {
			removed, err := removeOwned(change, staged.plan.AppID)
			if err != nil {
				return warnings, err
			}
			if !removed {
				warnings = append(warnings, fmt.Sprintf("left modified or unowned integration file unchanged: %s", change.Path))
			}
			continue
		}
		if err := verifyChangeTarget(change, staged.plan.AppID); err != nil {
			return warnings, err
		}
		tempPath := staged.staged[index]
		if tempPath == "" {
			return warnings, fmt.Errorf("integration output for %q was not staged", change.Path)
		}
		if _, err := os.Lstat(change.Path); errors.Is(err, os.ErrNotExist) {
			if err := os.Link(tempPath, change.Path); err != nil {
				return warnings, fmt.Errorf("create integration file %q: %w", change.Path, err)
			}
			if err := os.Remove(tempPath); err != nil {
				return warnings, fmt.Errorf("remove staged integration file %q: %w", tempPath, err)
			}
		} else if err == nil {
			if err := os.Rename(tempPath, change.Path); err != nil {
				return warnings, fmt.Errorf("replace integration file %q: %w", change.Path, err)
			}
		} else {
			return warnings, fmt.Errorf("inspect integration file %q: %w", change.Path, err)
		}
		delete(staged.staged, index)
		if err := syncDirectory(filepath.Dir(change.Path)); err != nil {
			warnings = append(warnings, fmt.Sprintf("could not sync integration directory %q: %v", filepath.Dir(change.Path), err))
		}
	}
	staged.cleaned = true
	return warnings, nil
}

func (staged *StagedPlan) Cleanup() error {
	if staged == nil || staged.cleaned {
		return nil
	}
	var result error
	for index, path := range staged.staged {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			result = errors.Join(result, fmt.Errorf("remove staged integration file %q: %w", path, err))
		}
		delete(staged.staged, index)
	}
	staged.cleaned = true
	return result
}

func (integrator *Integrator) ensureChangePath(path string) error {
	if !filepath.IsAbs(path) {
		return fmt.Errorf("integration path must be absolute: %q", path)
	}
	path = filepath.Clean(path)
	parent := filepath.Dir(path)
	if withinPath(integrator.dataHome, parent) {
		if err := os.MkdirAll(parent, 0o755); err != nil {
			return fmt.Errorf("create integration directory %q: %w", parent, err)
		}
	}
	info, err := os.Stat(parent)
	if err != nil {
		return fmt.Errorf("inspect integration directory %q: %w", parent, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("integration parent %q is not a directory", parent)
	}
	resolvedParent, err := filepath.EvalSymlinks(parent)
	if err != nil {
		return fmt.Errorf("resolve integration directory %q: %w", parent, err)
	}
	resolvedData, err := integrator.resolveDataHome()
	if err != nil {
		return err
	}
	allowed := withinPath(resolvedData, resolvedParent)
	if integrator.desktopDir != "" {
		resolvedDesktop, desktopErr := filepath.EvalSymlinks(integrator.desktopDir)
		if desktopErr == nil {
			allowed = allowed || withinPath(resolvedDesktop, resolvedParent)
		}
	}
	if !allowed {
		return fmt.Errorf("integration path %q resolves outside the XDG data and Desktop directories", path)
	}
	return nil
}

func (integrator *Integrator) resolveDataHome() (string, error) {
	integrator.dataMu.Lock()
	defer integrator.dataMu.Unlock()
	if integrator.resolvedData != "" {
		return integrator.resolvedData, nil
	}
	if err := os.MkdirAll(integrator.dataHome, 0o755); err != nil {
		return "", fmt.Errorf("create XDG data directory %q: %w", integrator.dataHome, err)
	}
	resolved, err := filepath.EvalSymlinks(integrator.dataHome)
	if err != nil {
		return "", fmt.Errorf("resolve XDG data directory %q: %w", integrator.dataHome, err)
	}
	integrator.resolvedData = resolved
	return resolved, nil
}

func verifyChangeTarget(change Change, appID string) error {
	info, err := os.Lstat(change.Path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("inspect integration file %q: %w", change.Path, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("refusing to replace non-regular integration file %q", change.Path)
	}
	switch change.Ownership {
	case ownershipDesktop:
		if info.Size() > maxDesktopFileSize {
			return fmt.Errorf("refusing to replace oversized desktop file %q", change.Path)
		}
		data, err := os.ReadFile(change.Path)
		if err != nil {
			return fmt.Errorf("read integration file %q: %w", change.Path, err)
		}
		if len(data) > maxDesktopFileSize || !ownedDesktopFile(data, appID) {
			return fmt.Errorf("refusing to replace unowned desktop file %q", change.Path)
		}
	case ownershipIcon:
		if info.Size() > maxIconFileSize {
			return fmt.Errorf("refusing to replace oversized icon %q", change.Path)
		}
		current := digestFile(change.Path)
		if current == "" {
			return fmt.Errorf("could not verify existing icon %q", change.Path)
		}
		if current == digest(change.Contents) {
			return nil
		}
		if change.PreviousSHA256 == "" {
			return fmt.Errorf("refusing to replace unowned icon %q", change.Path)
		}
		if current != change.PreviousSHA256 {
			return fmt.Errorf("refusing to replace modified icon %q", change.Path)
		}
	default:
		return fmt.Errorf("unknown integration ownership type %q", change.Ownership)
	}
	return nil
}

func removeOwned(change Change, appID string) (bool, error) {
	info, err := os.Lstat(change.Path)
	if errors.Is(err, os.ErrNotExist) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("inspect integration file %q: %w", change.Path, err)
	}
	if !info.Mode().IsRegular() {
		return false, nil
	}
	switch change.Ownership {
	case ownershipDesktop:
		if info.Size() > maxDesktopFileSize {
			return false, nil
		}
		data, err := os.ReadFile(change.Path)
		if err != nil {
			return false, err
		}
		if len(data) > maxDesktopFileSize || !ownedDesktopFile(data, appID) {
			return false, nil
		}
	case ownershipIcon:
		if info.Size() > maxIconFileSize {
			return false, nil
		}
		if change.PreviousSHA256 == "" || digestFile(change.Path) != change.PreviousSHA256 {
			return false, nil
		}
	default:
		return false, fmt.Errorf("unknown integration ownership type %q", change.Ownership)
	}
	if err := os.Remove(change.Path); err != nil {
		return false, fmt.Errorf("remove integration file %q: %w", change.Path, err)
	}
	return true, nil
}

func ownedDesktopFile(data []byte, appID string) bool {
	managed := false
	ownedID := false
	for _, line := range strings.Split(string(data), "\n") {
		switch strings.TrimSpace(line) {
		case "X-OMAI-Managed=true":
			managed = true
		case "X-OMAI-AppID=" + appID:
			ownedID = true
		}
	}
	return managed && ownedID
}

func validIconPNG(data []byte) bool {
	return icon.ValidPNG(data, maxIconFileSize)
}

func digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func digestFile(path string) string {
	file, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return ""
	}
	return hex.EncodeToString(hash.Sum(nil))
}

func withinPath(root, candidate string) bool {
	relative, err := filepath.Rel(root, candidate)
	return err == nil && (relative == "." || relative != ".." &&
		!strings.HasPrefix(relative, ".."+string(filepath.Separator)) && !filepath.IsAbs(relative))
}

func syncDirectory(path string) error {
	directory, err := os.Open(path)
	if err != nil {
		return err
	}
	defer directory.Close()
	return directory.Sync()
}

package desktop

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"omai/internal/jsonutil"
)

const (
	openHandlerDesktopName = "omai-appimage-open.desktop"
	openHandlerStateSchema = 1
	maxHandlerStateSize    = 64 << 10
)

// appImageMIMETypes returns a fresh slice so callers cannot mutate the
// handler's supported MIME list.
func appImageMIMETypes() []string {
	return []string{
		"application/x-iso9660-appimage",
		"application/x-appimage",
		"application/vnd.appimage",
	}
}

type handlerState struct {
	SchemaVersion int               `json:"schemaVersion"`
	Previous      map[string]string `json:"previousDefaults"`
}

type HandlerResult struct {
	MIMETypes []string
	Warnings  []string
}

// EnableOpenHandler registers the opt-in terminal-backed user MIME handler.
// It modifies only XDG_CONFIG_HOME/mimeapps.list and OMAI-owned files.
func EnableOpenHandler(dataHome, configHome, stateHome, executable string) (HandlerResult, error) {
	if err := validateHandlerPaths(dataHome, configHome, stateHome, executable); err != nil {
		return HandlerResult{}, err
	}
	applications := filepath.Join(dataHome, "applications")
	stateDir := filepath.Join(stateHome, "omai")
	if err := ensureHandlerDir(applications, 0o755); err != nil {
		return HandlerResult{}, err
	}
	if err := ensureHandlerDir(stateDir, 0o700); err != nil {
		return HandlerResult{}, err
	}
	if err := ensureHandlerDir(configHome, 0o755); err != nil {
		return HandlerResult{}, err
	}

	handlerPath := filepath.Join(applications, openHandlerDesktopName)
	handlerData, err := renderOpenHandler(executable)
	if err != nil {
		return HandlerResult{}, err
	}
	if err := verifyHandlerEntry(handlerPath); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return HandlerResult{}, err
		}
	}

	statePath := filepath.Join(stateDir, "open-handler.json")
	state, exists, err := readHandlerState(statePath)
	if err != nil {
		return HandlerResult{}, err
	}
	mimePath := filepath.Join(configHome, "mimeapps.list")
	mimeData, mimeMode, err := readMimeApps(mimePath)
	if err != nil {
		return HandlerResult{}, err
	}
	defaults := parseMimeDefaults(mimeData)
	if !exists {
		state = handlerState{SchemaVersion: openHandlerStateSchema, Previous: make(map[string]string)}
		for _, mime := range appImageMIMETypes() {
			if err := validateMimeDefault(defaults[mime]); err != nil {
				return HandlerResult{}, fmt.Errorf("invalid existing default for %q: %w", mime, err)
			}
			previous := defaults[mime]
			if defaultSelects(previous, openHandlerDesktopName) {
				// OMAI was already the default. There is nothing to restore
				// to on disable, and restoring it would leave a dead entry.
				previous = ""
			}
			state.Previous[mime] = previous
		}
	}

	// Persist the restoration data before changing a user's MIME defaults.
	if err := writeAtomic(handlerPath, handlerData, 0o644); err != nil {
		return HandlerResult{}, err
	}
	if !exists {
		stateData, err := json.MarshalIndent(state, "", "  ")
		if err != nil {
			_ = os.Remove(handlerPath)
			return HandlerResult{}, fmt.Errorf("encode open-handler state: %w", err)
		}
		stateData = append(stateData, '\n')
		if err := writeAtomic(statePath, stateData, 0o600); err != nil {
			_ = os.Remove(handlerPath)
			return HandlerResult{}, err
		}
	}

	changes := make(map[string]*string)
	for _, mime := range appImageMIMETypes() {
		current := defaults[mime]
		if exists && !defaultFirstSelects(current, openHandlerDesktopName) {
			// A repeated enable must not undo a user's later choice of a
			// different primary handler, even if OMAI is still a fallback.
			continue
		}
		if !defaultFirstSelects(current, openHandlerDesktopName) {
			value := setHandlerDefault(current, openHandlerDesktopName)
			changes[mime] = &value
		}
	}
	if len(changes) != 0 {
		updated := editMimeDefaults(mimeData, changes)
		if err := writeAtomic(mimePath, updated, mimeMode); err != nil {
			if !exists {
				_ = os.Remove(statePath)
				_ = os.Remove(handlerPath)
			}
			return HandlerResult{}, err
		}
	}
	return HandlerResult{MIMETypes: append([]string(nil), appImageMIMETypes()...)}, nil
}

// DisableOpenHandler restores saved defaults only where OMAI is still the
// selected default, then removes OMAI-owned handler and state files.
func DisableOpenHandler(dataHome, configHome, stateHome string) (HandlerResult, error) {
	if !filepath.IsAbs(dataHome) || !filepath.IsAbs(configHome) || !filepath.IsAbs(stateHome) {
		return HandlerResult{}, errors.New("XDG data, config, and state directories must be absolute")
	}
	applications := filepath.Join(dataHome, "applications")
	handlerPath := filepath.Join(applications, openHandlerDesktopName)
	statePath := filepath.Join(stateHome, "omai", "open-handler.json")
	state, exists, err := readHandlerState(statePath)
	if err != nil {
		return HandlerResult{}, err
	}
	if !exists {
		return HandlerResult{}, nil
	}
	if err := verifyHandlerEntry(handlerPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return HandlerResult{}, err
	}
	mimePath := filepath.Join(configHome, "mimeapps.list")
	mimeData, mimeMode, err := readMimeApps(mimePath)
	if err != nil {
		return HandlerResult{}, err
	}
	defaults := parseMimeDefaults(mimeData)
	changes := make(map[string]*string)
	for _, mime := range appImageMIMETypes() {
		current := defaults[mime]
		if !defaultSelects(current, openHandlerDesktopName) {
			continue
		}
		if previous := state.Previous[mime]; previous != "" {
			value := previous
			changes[mime] = &value
		} else {
			changes[mime] = removeHandlerDefault(current, openHandlerDesktopName)
		}
	}
	if len(changes) != 0 {
		if err := writeAtomic(mimePath, editMimeDefaults(mimeData, changes), mimeMode); err != nil {
			return HandlerResult{}, err
		}
	}
	if err := verifyHandlerEntry(handlerPath); err == nil {
		if err := os.Remove(handlerPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return HandlerResult{}, fmt.Errorf("remove OMAI open-handler entry: %w", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return HandlerResult{}, err
	}
	if err := os.Remove(statePath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return HandlerResult{}, fmt.Errorf("remove open-handler state: %w", err)
	}
	return HandlerResult{MIMETypes: append([]string(nil), appImageMIMETypes()...)}, nil
}

func validateHandlerPaths(dataHome, configHome, stateHome, executable string) error {
	// Ordered so error messages are deterministic.
	paths := []struct{ label, value string }{
		{"XDG data home", dataHome},
		{"XDG config home", configHome},
		{"XDG state home", stateHome},
		{"OMAI executable", executable},
	}
	for _, path := range paths {
		if !filepath.IsAbs(path.value) || strings.ContainsRune(path.value, '\x00') {
			return fmt.Errorf("%s must be an absolute path", path.label)
		}
	}
	return nil
}

func renderOpenHandler(executable string) ([]byte, error) {
	quoted, err := EscapeExecArgument(filepath.Clean(executable))
	if err != nil {
		return nil, err
	}
	return []byte("[Desktop Entry]\n" +
		"Type=Application\n" +
		"Name=Open AppImage with OMAI\n" +
		"NoDisplay=true\n" +
		"Terminal=true\n" +
		"Exec=" + quoted + " open -- %f\n" +
		"MimeType=" + strings.Join(appImageMIMETypes(), ";") + ";\n" +
		"X-OMAI-Managed=true\n" +
		"X-OMAI-OpenHandler=true\n"), nil
}

func verifyHandlerEntry(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("refusing to replace unowned open-handler path %q", path)
	}
	if info.Size() > maxDesktopFileSize {
		return fmt.Errorf("refusing to replace oversized open-handler file %q", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read open-handler file %q: %w", path, err)
	}
	if !ownedOpenHandler(data) {
		return fmt.Errorf("refusing to replace unowned open-handler file %q", path)
	}
	return nil
}

func ownedOpenHandler(data []byte) bool {
	lines := strings.Split(string(data), "\n")
	managed, handler := false, false
	for _, line := range lines {
		switch strings.TrimSpace(line) {
		case "X-OMAI-Managed=true":
			managed = true
		case "X-OMAI-OpenHandler=true":
			handler = true
		}
	}
	return managed && handler
}

func readHandlerState(path string) (handlerState, bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return handlerState{}, false, nil
	}
	if err != nil {
		return handlerState{}, false, fmt.Errorf("inspect open-handler state: %w", err)
	}
	if !info.Mode().IsRegular() || info.Size() > maxHandlerStateSize {
		return handlerState{}, false, errors.New("open-handler state is not a bounded regular file")
	}
	if info.Mode().Perm()&0o077 != 0 {
		return handlerState{}, false, errors.New("open-handler state permissions must be private (0600)")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return handlerState{}, false, fmt.Errorf("read open-handler state: %w", err)
	}
	var state handlerState
	if err := jsonutil.DecodeStrict(data, &state, "open-handler state"); err != nil {
		return handlerState{}, false, err
	}
	if state.SchemaVersion != openHandlerStateSchema || state.Previous == nil {
		return handlerState{}, false, errors.New("open-handler state has an unsupported schema or missing defaults")
	}
	for _, mime := range appImageMIMETypes() {
		value, ok := state.Previous[mime]
		if !ok {
			return handlerState{}, false, fmt.Errorf("open-handler state is missing %q", mime)
		}
		if err := validateMimeDefault(value); err != nil {
			return handlerState{}, false, fmt.Errorf("open-handler state has invalid default for %q: %w", mime, err)
		}
	}
	return state, true, nil
}

func validateMimeDefault(value string) error {
	if strings.TrimSpace(value) != value || strings.ContainsAny(value, "\x00\r\n=") {
		return errors.New("MIME default contains invalid whitespace or control characters")
	}
	parts := strings.Split(value, ";")
	for index, part := range parts {
		if part == "" && index == len(parts)-1 {
			continue
		}
		if part == "" || len(part) > 255 || part == "." || part == ".." ||
			strings.ContainsAny(part, "/\\") || strings.TrimSpace(part) != part {
			return fmt.Errorf("invalid desktop-file ID %q", part)
		}
	}
	return nil
}

func readMimeApps(path string) ([]byte, os.FileMode, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, 0o600, nil
	}
	if err != nil {
		return nil, 0, fmt.Errorf("inspect MIME defaults %q: %w", path, err)
	}
	if !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return nil, 0, fmt.Errorf("MIME defaults %q is not a bounded regular file", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, 0, fmt.Errorf("read MIME defaults %q: %w", path, err)
	}
	return data, info.Mode().Perm(), nil
}

func parseMimeDefaults(data []byte) map[string]string {
	result := make(map[string]string)
	inDefaults := false
	for _, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			inDefaults = line == "[Default Applications]"
			continue
		}
		if !inDefaults || line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		key = strings.TrimSpace(key)
		if ok && strings.HasPrefix(key, "application/") {
			result[key] = strings.TrimSpace(value)
		}
	}
	return result
}

func defaultSelects(value, desktopName string) bool {
	for _, candidate := range strings.Split(value, ";") {
		if strings.TrimSpace(candidate) == desktopName {
			return true
		}
	}
	return false
}

func defaultFirstSelects(value, desktopName string) bool {
	first := strings.TrimSpace(strings.Split(value, ";")[0])
	return first == desktopName
}

// setHandlerDefault puts OMAI first while preserving the user's other
// candidates as fallbacks.
func setHandlerDefault(value, desktopName string) string {
	parts := []string{desktopName}
	for _, part := range strings.Split(value, ";") {
		candidate := strings.TrimSpace(part)
		if candidate == "" || candidate == desktopName {
			continue
		}
		parts = append(parts, candidate)
	}
	return strings.Join(parts, ";") + ";"
}

// removeHandlerDefault drops OMAI from the default list. A nil result means
// no default remains and the key should be removed.
func removeHandlerDefault(value, desktopName string) *string {
	kept := make([]string, 0)
	for _, part := range strings.Split(value, ";") {
		candidate := strings.TrimSpace(part)
		if candidate == "" || candidate == desktopName {
			continue
		}
		kept = append(kept, candidate)
	}
	if len(kept) == 0 {
		return nil
	}
	result := strings.Join(kept, ";") + ";"
	return &result
}

func editMimeDefaults(data []byte, changes map[string]*string) []byte {
	lines := strings.Split(string(data), "\n")
	output := make([]string, 0, len(lines)+len(changes)+2)
	inDefaults := false
	foundDefaults := false
	inserted := false
	insertChanges := func() {
		if inserted {
			return
		}
		for _, mime := range appImageMIMETypes() {
			if value, changed := changes[mime]; changed && value != nil {
				output = append(output, mime+"="+*value)
			}
		}
		inserted = true
	}
	for _, raw := range lines {
		trimmed := strings.TrimSpace(raw)
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			if inDefaults {
				insertChanges()
			}
			inDefaults = trimmed == "[Default Applications]"
			if inDefaults {
				foundDefaults = true
			}
			output = append(output, raw)
			if inDefaults {
				insertChanges()
			}
			continue
		}
		if inDefaults {
			key, _, hasValue := strings.Cut(trimmed, "=")
			if hasValue {
				if _, changed := changes[strings.TrimSpace(key)]; changed {
					continue
				}
			}
		}
		output = append(output, raw)
	}
	if inDefaults {
		insertChanges()
	}
	if !foundDefaults {
		if len(output) != 0 && output[len(output)-1] != "" {
			output = append(output, "")
		}
		output = append(output, "[Default Applications]")
		inserted = false
		insertChanges()
	}
	return []byte(strings.Join(output, "\n"))
}

func ensureHandlerDir(path string, mode os.FileMode) error {
	if err := os.MkdirAll(path, mode); err != nil {
		return fmt.Errorf("create XDG handler directory %q: %w", path, err)
	}
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("inspect XDG handler directory %q: %w", path, err)
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("XDG handler path %q is not a real directory", path)
	}
	if mode == 0o700 {
		if err := os.Chmod(path, mode); err != nil {
			return fmt.Errorf("secure XDG state directory %q: %w", path, err)
		}
	}
	return nil
}

func writeAtomic(path string, data []byte, mode os.FileMode) error {
	if err := ensureHandlerDir(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if info, err := os.Lstat(path); err == nil {
		if !info.Mode().IsRegular() {
			return fmt.Errorf("refusing to replace non-regular file %q", path)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect output %q: %w", path, err)
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".omai-*.tmp")
	if err != nil {
		return fmt.Errorf("stage output %q: %w", path, err)
	}
	temp := file.Name()
	defer os.Remove(temp)
	if err := file.Chmod(mode); err != nil {
		_ = file.Close()
		return fmt.Errorf("set permissions for %q: %w", path, err)
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return fmt.Errorf("write staged output %q: %w", path, err)
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return fmt.Errorf("sync staged output %q: %w", path, err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close staged output %q: %w", path, err)
	}
	if err := os.Rename(temp, path); err != nil {
		return fmt.Errorf("replace output %q: %w", path, err)
	}
	if directory, err := os.Open(filepath.Dir(path)); err == nil {
		_ = directory.Sync()
		_ = directory.Close()
	}
	return nil
}

package store

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"

	"omai/internal/jsonutil"
	"omai/internal/manifest"
)

const (
	storeDirMode    = 0o700
	payloadFileMode = 0o700
	manifestMode    = 0o600
)

// Store owns the flat payload directory, per-app manifests, and private
// transaction files beneath one user's XDG data directory.
type Store struct {
	root     string
	metadata string
	staging  string
	lockDir  string
}

type StagedPayload struct {
	Path   string
	SHA256 string
}

type Lock struct {
	file *os.File
}

func New(root string) (*Store, error) {
	if !filepath.IsAbs(root) {
		return nil, fmt.Errorf("managed store path must be absolute, got %q", root)
	}
	root = filepath.Clean(root)
	return &Store{
		root:     root,
		metadata: filepath.Join(root, ".metadata"),
		staging:  filepath.Join(root, ".staging"),
		lockDir:  filepath.Join(root, ".metadata", ".locks"),
	}, nil
}

func (store *Store) Root() string {
	return store.root
}

func (store *Store) MetadataDir() string {
	return store.metadata
}

// Initialize creates OMAI-owned directories with private permissions and
// refuses symlinked store roots or metadata directories.
func (store *Store) Initialize() error {
	if store == nil {
		return errors.New("initialize store: store is nil")
	}
	if err := ensurePrivateDir(store.root); err != nil {
		return fmt.Errorf("initialize managed store: %w", err)
	}
	if err := ensurePrivateDir(store.metadata); err != nil {
		return fmt.Errorf("initialize manifest directory: %w", err)
	}
	if err := ensurePrivateDir(store.staging); err != nil {
		return fmt.Errorf("initialize staging directory: %w", err)
	}
	if err := ensurePrivateDir(store.lockDir); err != nil {
		return fmt.Errorf("initialize lock directory: %w", err)
	}
	return nil
}

func (store *Store) PayloadPath(commandName string) (string, error) {
	if !manifest.ValidCommandName(commandName) {
		return "", fmt.Errorf("invalid command name %q", commandName)
	}
	return filepath.Join(store.root, commandName), nil
}

func (store *Store) ManifestPath(id string) (string, error) {
	if !manifest.ValidAppID(id) {
		return "", fmt.Errorf("invalid app ID %q", id)
	}
	return filepath.Join(store.metadata, id+".json"), nil
}

func (store *Store) Load(id string) (manifest.Manifest, error) {
	path, err := store.ManifestPath(id)
	if err != nil {
		return manifest.Manifest{}, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return manifest.Manifest{}, fmt.Errorf("stat manifest %q: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return manifest.Manifest{}, fmt.Errorf("manifest %q is not a regular file", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return manifest.Manifest{}, fmt.Errorf("read manifest %q: %w", path, err)
	}
	var value manifest.Manifest
	if err := jsonutil.DecodeStrict(data, &value, fmt.Sprintf("manifest %q", path)); err != nil {
		return manifest.Manifest{}, err
	}
	if err := value.Validate(); err != nil {
		return manifest.Manifest{}, fmt.Errorf("validate manifest %q: %w", path, err)
	}
	if value.ID != id {
		return manifest.Manifest{}, fmt.Errorf("manifest %q contains mismatched ID %q", path, value.ID)
	}
	return value, nil
}

func (store *Store) List() ([]manifest.Manifest, error) {
	entries, err := os.ReadDir(store.metadata)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read manifest directory %q: %w", store.metadata, err)
	}
	result := make([]manifest.Manifest, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		id := strings.TrimSuffix(entry.Name(), ".json")
		value, err := store.Load(id)
		if err != nil {
			return nil, err
		}
		result = append(result, value)
	}
	sort.Slice(result, func(i, j int) bool {
		return result[i].ID < result[j].ID
	})
	return result, nil
}

func (store *Store) StagePayload(source io.Reader) (StagedPayload, error) {
	if source == nil {
		return StagedPayload{}, errors.New("stage payload: source is nil")
	}
	if err := store.Initialize(); err != nil {
		return StagedPayload{}, err
	}
	file, err := os.CreateTemp(store.staging, "payload-*.tmp")
	if err != nil {
		return StagedPayload{}, fmt.Errorf("create staged payload: %w", err)
	}
	stagedPath := file.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(stagedPath)
		}
	}()
	if err := file.Chmod(payloadFileMode); err != nil {
		_ = file.Close()
		return StagedPayload{}, fmt.Errorf("set staged payload permissions: %w", err)
	}
	digest := sha256.New()
	if _, err := io.Copy(io.MultiWriter(file, digest), source); err != nil {
		_ = file.Close()
		return StagedPayload{}, fmt.Errorf("copy payload into staging: %w", err)
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return StagedPayload{}, fmt.Errorf("sync staged payload: %w", err)
	}
	if err := file.Close(); err != nil {
		return StagedPayload{}, fmt.Errorf("close staged payload: %w", err)
	}
	cleanup = false
	return StagedPayload{Path: stagedPath, SHA256: hex.EncodeToString(digest.Sum(nil))}, nil
}

// NewStagingFile returns an exclusive, private temporary file on the store
// filesystem. Call FinalizeStagedPayload after writing a validated download.
func (store *Store) NewStagingFile() (*os.File, error) {
	if err := store.Initialize(); err != nil {
		return nil, err
	}
	file, err := os.CreateTemp(store.staging, "update-*.tmp")
	if err != nil {
		return nil, fmt.Errorf("create staged update file: %w", err)
	}
	if err := file.Chmod(0o600); err != nil {
		_ = file.Close()
		_ = os.Remove(file.Name())
		return nil, fmt.Errorf("secure staged update file: %w", err)
	}
	return file, nil
}

// FinalizeStagedPayload verifies that path is an OMAI staging file, marks it
// executable, syncs it, and computes its digest for transactional commit.
func (store *Store) FinalizeStagedPayload(path string) (StagedPayload, error) {
	if !within(store.staging, filepath.Clean(path)) {
		return StagedPayload{}, errors.New("staged update file is outside the managed staging directory")
	}
	info, err := os.Lstat(path)
	if err != nil {
		return StagedPayload{}, fmt.Errorf("inspect staged update file %q: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return StagedPayload{}, fmt.Errorf("staged update file %q is not a regular file", path)
	}
	file, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return StagedPayload{}, fmt.Errorf("open staged update file %q: %w", path, err)
	}
	if err := file.Chmod(payloadFileMode); err != nil {
		_ = file.Close()
		return StagedPayload{}, fmt.Errorf("set staged update permissions: %w", err)
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return StagedPayload{}, fmt.Errorf("sync staged update file: %w", err)
	}
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		_ = file.Close()
		return StagedPayload{}, fmt.Errorf("hash staged update file: %w", err)
	}
	if err := file.Close(); err != nil {
		return StagedPayload{}, fmt.Errorf("close staged update file: %w", err)
	}
	return StagedPayload{Path: path, SHA256: hex.EncodeToString(hash.Sum(nil))}, nil
}

func (store *Store) DiscardStage(staged StagedPayload) error {
	if staged.Path == "" {
		return nil
	}
	if !within(store.staging, staged.Path) {
		return fmt.Errorf("refusing to discard staging file outside %q", store.staging)
	}
	if err := os.Remove(staged.Path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove staged payload %q: %w", staged.Path, err)
	}
	return nil
}

// Commit installs the staged payload and its manifest together. A failed
// runtime commit restores the prior payload and manifest before returning.
func (store *Store) Commit(staged StagedPayload, value manifest.Manifest, replace bool) error {
	if err := value.Validate(); err != nil {
		return fmt.Errorf("commit manifest: %w", err)
	}
	if !within(store.staging, staged.Path) {
		return fmt.Errorf("staged payload is outside the managed staging directory")
	}
	stageInfo, err := os.Lstat(staged.Path)
	if err != nil {
		return fmt.Errorf("stat staged payload %q: %w", staged.Path, err)
	}
	if !stageInfo.Mode().IsRegular() {
		return fmt.Errorf("staged payload %q is not a regular file", staged.Path)
	}
	if err := verifyDigest(staged.Path, staged.SHA256); err != nil {
		return err
	}
	if value.SHA256 != staged.SHA256 {
		return fmt.Errorf("manifest digest %q does not match staged payload digest %q", value.SHA256, staged.SHA256)
	}
	if err := store.Initialize(); err != nil {
		return err
	}
	registryLock, err := store.LockRegistry()
	if err != nil {
		return err
	}
	defer registryLock.Close()
	payloadPath, err := store.PayloadPath(value.CommandName)
	if err != nil {
		return err
	}
	manifestPath, err := store.ManifestPath(value.ID)
	if err != nil {
		return err
	}
	if err := store.ensureCommandOwnership(value.ID, value.CommandName, payloadPath, replace); err != nil {
		return err
	}

	stagedManifest, err := store.stageManifest(value)
	if err != nil {
		return err
	}
	defer os.Remove(stagedManifest)

	payloadBackup, err := backupExisting(payloadPath, store.staging, replace)
	if err != nil {
		return err
	}
	manifestBackup, err := backupExisting(manifestPath, store.staging, replace)
	if err != nil {
		restoreErr := restoreBackup(payloadPath, payloadBackup)
		return errors.Join(err, restoreErr)
	}
	rollback := func(cause error) error {
		removePayloadErr := os.Remove(payloadPath)
		if errors.Is(removePayloadErr, os.ErrNotExist) {
			removePayloadErr = nil
		}
		removeManifestErr := os.Remove(manifestPath)
		if errors.Is(removeManifestErr, os.ErrNotExist) {
			removeManifestErr = nil
		}
		restorePayloadErr := restoreBackup(payloadPath, payloadBackup)
		restoreManifestErr := restoreBackup(manifestPath, manifestBackup)
		return errors.Join(cause, removePayloadErr, removeManifestErr, restorePayloadErr, restoreManifestErr)
	}
	if err := os.Rename(staged.Path, payloadPath); err != nil {
		return rollback(fmt.Errorf("commit managed payload: %w", err))
	}
	if err := os.Rename(stagedManifest, manifestPath); err != nil {
		return rollback(fmt.Errorf("commit app manifest: %w", err))
	}
	if err := syncDirectory(store.root); err != nil {
		return rollback(fmt.Errorf("sync managed store: %w", err))
	}
	if err := syncDirectory(store.metadata); err != nil {
		return rollback(fmt.Errorf("sync manifest directory: %w", err))
	}
	// Both files and directory entries are committed at this point. A failure
	// to delete the old backups is harmless: they live in the private staging
	// directory and a later invocation can discard them. Reporting it as an
	// error would tell the user the install failed even though it succeeded.
	_ = errors.Join(removeBackup(payloadBackup), removeBackup(manifestBackup))
	return nil
}

func (store *Store) WriteManifest(value manifest.Manifest) error {
	if err := value.Validate(); err != nil {
		return fmt.Errorf("write manifest: %w", err)
	}
	if err := store.Initialize(); err != nil {
		return err
	}
	path, err := store.ManifestPath(value.ID)
	if err != nil {
		return err
	}
	if err := ensureReplaceableRegularFile(path); err != nil {
		return err
	}
	stage, err := store.stageManifest(value)
	if err != nil {
		return err
	}
	defer os.Remove(stage)
	if err := os.Rename(stage, path); err != nil {
		return fmt.Errorf("replace manifest %q: %w", path, err)
	}
	return syncDirectory(store.metadata)
}

// Remove atomically moves a managed payload and manifest out of their public
// locations before discarding them. The app lock is owned by the caller;
// LockRegistry protects command-name ownership against concurrent installs.
func (store *Store) Remove(id, commandName string, removePayload bool) error {
	if !manifest.ValidAppID(id) || !manifest.ValidCommandName(commandName) {
		return errors.New("remove managed app: invalid app ID or command name")
	}
	if err := store.Initialize(); err != nil {
		return err
	}
	registryLock, err := store.LockRegistry()
	if err != nil {
		return err
	}
	defer registryLock.Close()

	current, err := store.Load(id)
	if err != nil {
		return err
	}
	if current.CommandName != commandName {
		return fmt.Errorf("app %q is registered under command %q, not %q", id, current.CommandName, commandName)
	}
	payloadPath, _ := store.PayloadPath(commandName)
	manifestPath, _ := store.ManifestPath(id)
	if removePayload {
		if err := ensureReplaceableRegularFile(payloadPath); err != nil {
			return err
		}
	}
	if err := ensureReplaceableRegularFile(manifestPath); err != nil {
		return err
	}

	var payloadBackup string
	if removePayload {
		payloadBackup, err = backupExisting(payloadPath, store.staging, true)
		if err != nil {
			return err
		}
	}
	manifestBackup, err := backupExisting(manifestPath, store.staging, true)
	if err != nil {
		return errors.Join(err, restoreBackup(payloadPath, payloadBackup))
	}
	rollback := func(cause error) error {
		restorePayloadErr := restoreBackup(payloadPath, payloadBackup)
		restoreManifestErr := restoreBackup(manifestPath, manifestBackup)
		return errors.Join(cause, restorePayloadErr, restoreManifestErr)
	}
	if err := syncDirectory(store.root); err != nil {
		return rollback(fmt.Errorf("sync managed store after removal: %w", err))
	}
	if err := syncDirectory(store.metadata); err != nil {
		return rollback(fmt.Errorf("sync manifest directory after removal: %w", err))
	}
	// The app is already removed at this point. Failing to delete a backup
	// would leave a harmless private staging file, so it must not turn a
	// successful removal into a user-visible error.
	_ = errors.Join(removeBackup(payloadBackup), removeBackup(manifestBackup))
	return nil
}

func (store *Store) Lock(id string) (*Lock, error) {
	if _, err := store.ManifestPath(id); err != nil {
		return nil, err
	}
	return store.lock(id + ".lock")
}

// LockRegistry serializes commits that can collide across different app IDs,
// such as two apps choosing the same flat command filename.
func (store *Store) LockRegistry() (*Lock, error) {
	return store.lock("registry.lock")
}

func (store *Store) lock(fileName string) (*Lock, error) {
	if err := store.Initialize(); err != nil {
		return nil, err
	}
	path := filepath.Join(store.lockDir, fileName)
	fd, err := syscall.Open(path, syscall.O_CREAT|syscall.O_RDWR|syscall.O_CLOEXEC|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open app lock %q: %w", path, err)
	}
	file := os.NewFile(uintptr(fd), path)
	if err := syscall.Flock(fd, syscall.LOCK_EX); err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("lock %q: %w", fileName, err)
	}
	return &Lock{file: file}, nil
}

func (lock *Lock) Close() error {
	if lock == nil || lock.file == nil {
		return nil
	}
	fd := int(lock.file.Fd())
	unlockErr := syscall.Flock(fd, syscall.LOCK_UN)
	closeErr := lock.file.Close()
	lock.file = nil
	return errors.Join(unlockErr, closeErr)
}

func (store *Store) ensureCommandOwnership(id, commandName, payloadPath string, replace bool) error {
	manifests, err := store.List()
	if err != nil {
		return fmt.Errorf("check command-name ownership: %w", err)
	}
	var current *manifest.Manifest
	for _, existing := range manifests {
		if existing.ID == id {
			copy := existing
			current = &copy
		}
		if existing.CommandName == commandName && existing.ID != id {
			return fmt.Errorf("command name %q is already assigned to app %q", commandName, existing.ID)
		}
	}
	if current != nil && current.CommandName != commandName {
		// Committing under a new command name would leave the old payload
		// orphaned on disk. Rename moves the payload and manifest together.
		return fmt.Errorf("app %q is registered under command %q; use the rename command to change it", id, current.CommandName)
	}
	if err := ensureReplaceableRegularFile(payloadPath); err != nil {
		return err
	}
	if _, err := os.Lstat(payloadPath); err == nil {
		if current == nil || current.CommandName != commandName {
			return fmt.Errorf("payload path %q is not owned by app %q; refusing to overwrite it", payloadPath, id)
		}
		if !replace {
			return fmt.Errorf("managed payload path %q already exists; replacement must be explicit", payloadPath)
		}
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect managed payload path %q: %w", payloadPath, err)
	}
	manifestPath, err := store.ManifestPath(id)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(manifestPath); err == nil {
		if current == nil {
			return fmt.Errorf("manifest path %q is not a valid managed manifest", manifestPath)
		}
		if !replace {
			return fmt.Errorf("app ID %q is already installed; replacement must be explicit", id)
		}
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect manifest path %q: %w", manifestPath, err)
	}
	return nil
}

func (store *Store) stageManifest(value manifest.Manifest) (string, error) {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return "", fmt.Errorf("encode manifest: %w", err)
	}
	data = append(data, '\n')
	file, err := os.CreateTemp(store.metadata, "."+value.ID+"-*.tmp")
	if err != nil {
		return "", fmt.Errorf("create staged manifest: %w", err)
	}
	path := file.Name()
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(path)
		}
	}()
	if err := file.Chmod(manifestMode); err != nil {
		_ = file.Close()
		return "", fmt.Errorf("set manifest permissions: %w", err)
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return "", fmt.Errorf("write staged manifest: %w", err)
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return "", fmt.Errorf("sync staged manifest: %w", err)
	}
	if err := file.Close(); err != nil {
		return "", fmt.Errorf("close staged manifest: %w", err)
	}
	ok = true
	return path, nil
}

func ensurePrivateDir(path string) error {
	if err := os.MkdirAll(path, storeDirMode); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%q is not a real directory", path)
	}
	return os.Chmod(path, storeDirMode)
}

func ensureReplaceableRegularFile(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("inspect path %q: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("refusing to replace non-regular file %q", path)
	}
	return nil
}

func backupExisting(path, stagingDir string, required bool) (string, error) {
	if err := ensureReplaceableRegularFile(path); err != nil {
		return "", err
	}
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return "", nil
	} else if err != nil {
		return "", fmt.Errorf("inspect existing file %q: %w", path, err)
	}
	if !required {
		return "", fmt.Errorf("refusing to overwrite existing file %q", path)
	}
	file, err := os.CreateTemp(stagingDir, "backup-*.tmp")
	if err != nil {
		return "", fmt.Errorf("create backup name for %q: %w", path, err)
	}
	backup := file.Name()
	if err := file.Close(); err != nil {
		_ = os.Remove(backup)
		return "", err
	}
	if err := os.Remove(backup); err != nil {
		_ = os.Remove(backup)
		return "", err
	}
	if err := os.Rename(path, backup); err != nil {
		return "", fmt.Errorf("backup existing file %q: %w", path, err)
	}
	return backup, nil
}

func restoreBackup(path, backup string) error {
	if backup == "" {
		return nil
	}
	if info, err := os.Lstat(path); err == nil {
		if !info.Mode().IsRegular() {
			return fmt.Errorf("refuse to restore non-regular file %q", path)
		}
		if err := os.Remove(path); err != nil {
			return fmt.Errorf("clear path %q before restore: %w", path, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect path %q before restore: %w", path, err)
	}
	if err := os.Rename(backup, path); err != nil {
		return fmt.Errorf("restore %q from backup: %w", path, err)
	}
	return nil
}

func removeBackup(path string) error {
	if path == "" {
		return nil
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove backup %q: %w", path, err)
	}
	return nil
}

func verifyDigest(path, expected string) error {
	file, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open staged payload %q: %w", path, err)
	}
	defer file.Close()
	digest := sha256.New()
	if _, err := io.Copy(digest, file); err != nil {
		return fmt.Errorf("hash staged payload %q: %w", path, err)
	}
	actual := hex.EncodeToString(digest.Sum(nil))
	if actual != expected {
		return fmt.Errorf("staged payload digest changed (got %s, expected %s)", actual, expected)
	}
	return nil
}

func within(root, candidate string) bool {
	relative, err := filepath.Rel(root, candidate)
	if err != nil {
		return false
	}
	return relative != "." && relative != ".." &&
		!strings.HasPrefix(relative, ".."+string(filepath.Separator)) &&
		!filepath.IsAbs(relative)
}

func syncDirectory(path string) error {
	directory, err := os.Open(path)
	if err != nil {
		return err
	}
	defer directory.Close()
	err = directory.Sync()
	if errors.Is(err, syscall.EINVAL) || errors.Is(err, syscall.ENOSYS) || errors.Is(err, syscall.ENOTSUP) {
		// Some filesystems do not support fsync on directories. The renames
		// have already succeeded, so refusing the whole operation would make
		// OMAI unusable on otherwise healthy filesystems.
		return nil
	}
	return err
}

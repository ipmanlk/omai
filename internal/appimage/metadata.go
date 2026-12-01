package appimage

import (
	"bytes"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/go-filesystems/squashfs"

	"omai/internal/icon"
	"omai/internal/manifest"
)

const (
	maxDesktopEntryBytes = 64 << 10
	maxAppStreamBytes    = 256 << 10
	maxIconBytes         = 1 << 20
	maxRootEntries       = 4096
	maxMetainfoEntries   = 256
	maxELFStringTable    = 4 << 20
	maxUpdateInfoBytes   = 64 << 10
)

// Metadata contains non-executable fields read from an AppImage.
type Metadata struct {
	DisplayName       string
	Comment           string
	Categories        []string
	DesktopFileID     string
	AppStreamID       string
	XAppImageName     string
	Version           string
	ArchitectureHint  string
	Terminal          bool
	IntegrationOptOut bool
	IconName          string
	IconData          []byte
	IconMIME          string
}

func fallbackMetadata(path string) Metadata {
	return Metadata{
		DisplayName: pathBase(path),
		IconName:    "application-x-executable",
	}
}

func pathBase(value string) string {
	if value == "" {
		return "AppImage"
	}
	return path.Base(strings.ReplaceAll(value, `\`, "/"))
}

func readSquashFSMetadata(file *os.File, offset, fileSize int64, fallback Metadata) (metadata Metadata, err error) {
	metadata = fallback
	defer func() {
		if recovered := recover(); recovered != nil {
			metadata = fallback
			err = fmt.Errorf("metadata reader rejected malformed SquashFS data: %v", recovered)
		}
	}()

	if offset < 0 || offset >= fileSize {
		return fallback, errors.New("invalid SquashFS offset")
	}
	reader := io.NewSectionReader(file, offset, fileSize-offset)
	filesystem, err := squashfs.Open(reader, fileSize-offset)
	if err != nil {
		return fallback, fmt.Errorf("open embedded SquashFS: %w", err)
	}
	defer filesystem.Close()
	filesystem.SetMaxDataCache(8 << 20)
	filesystem.SetReadParallelism(1)

	metadata, err = readArchiveMetadata(squashFSArchive{filesystem: filesystem}, fallback)
	if err != nil {
		return fallback, err
	}
	return metadata, nil
}

type archiveEntry struct {
	name        string
	isRegular   bool
	isDirectory bool
}

type metadataArchive interface {
	ListDir(string) ([]archiveEntry, error)
	ReadRegularFile(string, int64) ([]byte, error)
}

type squashFSArchive struct {
	filesystem *squashfs.FS
}

func (archive squashFSArchive) ListDir(name string) ([]archiveEntry, error) {
	entries, err := archive.filesystem.ListDir(name)
	if err != nil {
		return nil, err
	}
	if len(entries) > maxRootEntries {
		return nil, fmt.Errorf("archive directory %q has too many entries (%d)", name, len(entries))
	}
	result := make([]archiveEntry, 0, len(entries))
	for _, entry := range entries {
		info, err := archive.filesystem.Stat(path.Join(name, entry.Name()))
		if err != nil {
			continue
		}
		result = append(result, archiveEntry{
			name:        entry.Name(),
			isRegular:   info.Mode()&0170000 == 0100000,
			isDirectory: info.Mode()&0170000 == 0040000,
		})
	}
	return result, nil
}

func (archive squashFSArchive) ReadRegularFile(name string, limit int64) ([]byte, error) {
	return readSquashFSRegularFile(archive.filesystem, name, limit)
}

func readArchiveMetadata(filesystem metadataArchive, fallback Metadata) (Metadata, error) {
	metadata := fallback
	rootEntries, err := filesystem.ListDir("/")
	if err != nil {
		return fallback, fmt.Errorf("read AppDir root: %w", err)
	}
	if len(rootEntries) > maxRootEntries {
		return fallback, fmt.Errorf("AppDir root has too many entries (%d)", len(rootEntries))
	}
	metadata.IntegrationOptOut = hasIntegrationOptOut(filesystem, rootEntries)

	desktopNames := make([]string, 0, 4)
	for _, entry := range rootEntries {
		name := entry.name
		if !entry.isRegular || !safeArchiveBase(name) {
			continue
		}
		if strings.EqualFold(path.Ext(name), ".desktop") {
			desktopNames = append(desktopNames, name)
		}
	}
	sort.Strings(desktopNames)
	for _, name := range desktopNames {
		data, readErr := filesystem.ReadRegularFile(path.Join("/", name), maxDesktopEntryBytes)
		if readErr != nil {
			continue
		}
		parsed, parseErr := parseDesktopEntry(name, data)
		if parseErr == nil {
			metadata = mergeDesktopMetadata(metadata, parsed)
			break
		}
	}

	appstream, appstreamErr := readAppStream(filesystem)
	if appstreamErr == nil {
		if metadata.AppStreamID == "" {
			metadata.AppStreamID = appstream.ID
		}
		if metadata.DisplayName == fallback.DisplayName && appstream.Name != "" {
			metadata.DisplayName = appstream.Name
		}
		if appstream.Version != "" {
			metadata.Version = appstream.Version
		}
	}

	iconName, iconData := readAppIcon(filesystem, metadata.IconName)
	if len(iconData) != 0 {
		metadata.IconName = iconName
		metadata.IconData = iconData
		metadata.IconMIME = "image/png"
	} else {
		metadata.IconName = "application-x-executable"
	}
	return metadata, nil
}

type desktopMetadata struct {
	DisplayName       string
	Comment           string
	Categories        []string
	DesktopFileID     string
	XAppImageName     string
	Version           string
	ArchitectureHint  string
	Terminal          bool
	IntegrationOptOut bool
	IconName          string
}

func parseDesktopEntry(fileName string, data []byte) (desktopMetadata, error) {
	var result desktopMetadata
	if len(data) > maxDesktopEntryBytes || !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return result, errors.New("desktop entry is too large or not valid UTF-8")
	}
	inDesktopEntry := false
	seenDesktopGroup := false
	for _, rawLine := range strings.Split(string(data), "\n") {
		line := strings.TrimSuffix(rawLine, "\r")
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			if seenDesktopGroup {
				inDesktopEntry = false
			} else if line == "[Desktop Entry]" {
				inDesktopEntry = true
				seenDesktopGroup = true
			}
			continue
		}
		if !inDesktopEntry {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok || !manifest.ValidDesktopKey(key) {
			continue
		}
		value, err := unescapeDesktopValue(value)
		if err != nil {
			continue
		}
		switch key {
		case "Name":
			if result.DisplayName == "" {
				result.DisplayName = strings.TrimSpace(value)
			}
		case "Comment":
			if result.Comment == "" {
				result.Comment = strings.TrimSpace(value)
			}
		case "Categories":
			result.Categories = sanitizeCategories(value)
		case "Icon":
			if result.IconName == "" && safeIconName(value) {
				result.IconName = value
			}
		case "Terminal":
			result.Terminal = value == "true"
		case "X-AppImage-Integrate":
			result.IntegrationOptOut = value == "false"
		case "X-AppImage-Name":
			result.XAppImageName = value
		case "X-AppImage-Version":
			result.Version = value
		case "X-AppImage-Arch":
			result.ArchitectureHint = value
		}
	}
	if result.DisplayName == "" && result.Comment == "" && result.XAppImageName == "" &&
		result.Version == "" && result.ArchitectureHint == "" && result.IconName == "" && !result.IntegrationOptOut {
		return desktopMetadata{}, errors.New("desktop entry has no usable metadata")
	}
	result.DesktopFileID = fileName
	return result, nil
}

func mergeDesktopMetadata(metadata Metadata, desktop desktopMetadata) Metadata {
	if desktop.DisplayName != "" {
		metadata.DisplayName = desktop.DisplayName
	}
	if desktop.Comment != "" {
		metadata.Comment = desktop.Comment
	}
	if len(desktop.Categories) != 0 {
		metadata.Categories = desktop.Categories
	}
	metadata.DesktopFileID = desktop.DesktopFileID
	metadata.XAppImageName = desktop.XAppImageName
	if desktop.Version != "" {
		metadata.Version = desktop.Version
	}
	metadata.ArchitectureHint = desktop.ArchitectureHint
	metadata.Terminal = desktop.Terminal
	metadata.IntegrationOptOut = metadata.IntegrationOptOut || desktop.IntegrationOptOut
	if desktop.IconName != "" {
		metadata.IconName = desktop.IconName
	}
	return metadata
}

func readAppStream(filesystem metadataArchive) (appStreamMetadata, error) {
	var result appStreamMetadata
	entries, err := listMetadataDirectory(filesystem, "/usr/share/metainfo")
	if err != nil {
		return result, err
	}
	if len(entries) > maxMetainfoEntries {
		return result, fmt.Errorf("metainfo directory has too many entries (%d)", len(entries))
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		name := entry.name
		if entry.isRegular && safeArchiveBase(name) &&
			(strings.HasSuffix(strings.ToLower(name), ".metainfo.xml") || strings.HasSuffix(strings.ToLower(name), ".appdata.xml")) {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	for _, name := range names {
		data, err := filesystem.ReadRegularFile(path.Join("/usr/share/metainfo", name), maxAppStreamBytes)
		if err != nil {
			continue
		}
		parsed, err := parseAppStream(data)
		if err == nil && parsed.ID != "" {
			return parsed, nil
		}
	}
	return result, errors.New("no valid AppStream component metadata")
}

type appStreamMetadata struct {
	ID      string
	Name    string
	Version string
}

func parseAppStream(data []byte) (appStreamMetadata, error) {
	var result appStreamMetadata
	if len(data) > maxAppStreamBytes || !utf8.Valid(data) {
		return result, errors.New("AppStream metadata is too large or not valid UTF-8")
	}
	decoder := xml.NewDecoder(bytes.NewReader(data))
	for tokens := 0; tokens < 10000; tokens++ {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return result, err
		}
		start, ok := token.(xml.StartElement)
		if !ok || start.Name.Local != "component" {
			continue
		}
		var component struct {
			ID       string `xml:"id"`
			Name     string `xml:"name"`
			Releases struct {
				Items []struct {
					Version string `xml:"version,attr"`
				} `xml:"release"`
			} `xml:"releases"`
		}
		if err := decoder.DecodeElement(&component, &start); err != nil {
			return result, err
		}
		result.ID = strings.TrimSpace(component.ID)
		result.Name = strings.TrimSpace(component.Name)
		for _, release := range component.Releases.Items {
			if version := strings.TrimSpace(release.Version); version != "" {
				result.Version = version
				break
			}
		}
		return result, nil
	}
	return result, errors.New("AppStream metadata has no component")
}

func readSquashFSRegularFile(filesystem *squashfs.FS, name string, limit int64) ([]byte, error) {
	info, err := filesystem.Stat(name)
	if err != nil {
		return nil, err
	}
	if info.Mode()&0170000 != 0100000 {
		return nil, errors.New("archive entry is not a regular file")
	}
	if info.Size() > uint64(limit) {
		return nil, fmt.Errorf("archive file %q exceeds the %d-byte metadata limit", name, limit)
	}
	return filesystem.ReadFileLimit(name, limit)
}

type iconCandidate struct {
	name string
	path string
}

func readAppIcon(filesystem metadataArchive, requested string) (string, []byte) {
	candidates := make([]iconCandidate, 0, 10)
	if safeIconName(requested) {
		candidates = append(candidates, iconCandidate{name: requested, path: "/" + requested + ".png"})
		for _, size := range []string{"512x512", "256x256", "128x128", "64x64", "48x48", "32x32", "24x24", "16x16"} {
			candidates = append(candidates, iconCandidate{
				name: requested,
				path: "/usr/share/icons/hicolor/" + size + "/apps/" + requested + ".png",
			})
		}
	}
	candidates = append(candidates, iconCandidate{name: "appimage-diricon", path: "/.DirIcon"})
	for _, candidate := range candidates {
		data, err := filesystem.ReadRegularFile(candidate.path, maxIconBytes)
		if err != nil || !validPNG(data) {
			continue
		}
		return candidate.name, data
	}
	return "", nil
}

func hasIntegrationOptOut(filesystem metadataArchive, rootEntries []archiveEntry) bool {
	for _, entry := range rootEntries {
		if !entry.isRegular && !entry.isDirectory {
			continue
		}
		if strings.EqualFold(entry.name, "no_desktopintegration") ||
			strings.EqualFold(entry.name, ".no_desktopintegration") {
			return true
		}
		if !entry.isDirectory || !strings.EqualFold(entry.name, "AppImageKit") {
			continue
		}
		entries, err := filesystem.ListDir("/" + entry.name)
		if err != nil {
			continue
		}
		for _, marker := range entries {
			if marker.isRegular && strings.EqualFold(marker.name, "no_desktopintegration") {
				return true
			}
		}
	}
	return false
}

func listMetadataDirectory(filesystem metadataArchive, name string) ([]archiveEntry, error) {
	entries, err := filesystem.ListDir(name)
	if err != nil {
		return nil, err
	}
	if len(entries) > maxMetainfoEntries {
		return nil, fmt.Errorf("metadata directory %q has too many entries (%d)", name, len(entries))
	}
	return entries, nil
}

func validPNG(data []byte) bool {
	return icon.ValidPNG(data, maxIconBytes)
}

func safeArchiveBase(name string) bool {
	return name != "" && name != "." && name != ".." && path.Base(name) == name && !strings.ContainsAny(name, `/\`)
}

func safeIconName(name string) bool {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
		return false
	}
	for _, character := range name {
		if !(character >= 'a' && character <= 'z') &&
			!(character >= 'A' && character <= 'Z') &&
			!(character >= '0' && character <= '9') &&
			character != '.' && character != '_' && character != '-' {
			return false
		}
	}
	return true
}

func sanitizeCategories(value string) []string {
	return manifest.SanitizeCategories(strings.Split(value, ";"))
}

func unescapeDesktopValue(value string) (string, error) {
	if !strings.ContainsRune(value, '\\') {
		return value, nil
	}
	var result strings.Builder
	result.Grow(len(value))
	for index := 0; index < len(value); index++ {
		if value[index] != '\\' {
			result.WriteByte(value[index])
			continue
		}
		index++
		if index >= len(value) {
			return "", errors.New("trailing desktop-entry escape")
		}
		switch value[index] {
		case 's':
			result.WriteByte(' ')
		case 'n':
			result.WriteByte('\n')
		case 't':
			result.WriteByte('\t')
		case 'r':
			result.WriteByte('\r')
		case '\\':
			result.WriteByte('\\')
		default:
			return "", fmt.Errorf("invalid desktop-entry escape \\%c", value[index])
		}
	}
	return result.String(), nil
}

func readType1UpdateInfo(file *os.File, fileSize int64) string {
	const updateInfoOffset = isoVolumeDescriptor + 883
	const updateInfoLength = 512
	if fileSize < updateInfoOffset+updateInfoLength {
		return ""
	}
	data := make([]byte, updateInfoLength)
	if _, err := file.ReadAt(data, updateInfoOffset); err != nil {
		return ""
	}
	return cleanUpdateInformation(data)
}

func readType2UpdateInfo(file *os.File, header []byte, fileSize int64) string {
	data, err := readELFSection(file, header, fileSize, ".upd_info", maxUpdateInfoBytes)
	if err != nil {
		return ""
	}
	return cleanUpdateInformation(data)
}

func cleanUpdateInformation(data []byte) string {
	if index := bytes.IndexByte(data, 0); index >= 0 {
		data = data[:index]
	}
	value := strings.TrimSpace(string(data))
	if !utf8.ValidString(value) {
		return ""
	}
	return value
}

func readELFSection(file *os.File, header []byte, fileSize int64, name string, maxSize int64) ([]byte, error) {
	sectionOffset := binary.LittleEndian.Uint64(header[40:48])
	entrySize := uint64(binary.LittleEndian.Uint16(header[58:60]))
	sectionCount := uint64(binary.LittleEndian.Uint16(header[60:62]))
	nameTableIndex := uint64(binary.LittleEndian.Uint16(header[62:64]))
	if sectionOffset == 0 || entrySize < elf64SectionHeaderLen {
		return nil, errors.New("ELF section table is absent")
	}
	readSectionHeader := func(index uint64) ([]byte, error) {
		if sectionCount != 0 && index >= sectionCount {
			return nil, errors.New("ELF section index is out of range")
		}
		offset := sectionOffset + index*entrySize
		if _, err := tableEnd(offset, elf64SectionHeaderLen, 1, fileSize); err != nil {
			return nil, err
		}
		data := make([]byte, elf64SectionHeaderLen)
		_, err := file.ReadAt(data, int64(offset))
		return data, err
	}
	sectionZero, err := readSectionHeader(0)
	if err != nil {
		return nil, err
	}
	if sectionCount == 0 {
		sectionCount = binary.LittleEndian.Uint64(sectionZero[32:40])
	}
	if sectionCount == 0 || sectionCount > 65535 {
		return nil, errors.New("unsupported ELF section count")
	}
	if nameTableIndex == 0xffff {
		nameTableIndex = uint64(binary.LittleEndian.Uint32(sectionZero[40:44]))
	}
	if nameTableIndex >= sectionCount {
		return nil, errors.New("ELF section-name table index is out of range")
	}
	if _, err := tableEnd(sectionOffset, entrySize, sectionCount, fileSize); err != nil {
		return nil, err
	}
	nameTableHeader, err := readSectionHeader(nameTableIndex)
	if err != nil {
		return nil, err
	}
	nameTableOffset := binary.LittleEndian.Uint64(nameTableHeader[24:32])
	nameTableSize := binary.LittleEndian.Uint64(nameTableHeader[32:40])
	if nameTableSize == 0 || nameTableSize > maxELFStringTable ||
		nameTableOffset > uint64(fileSize) || nameTableSize > uint64(fileSize)-nameTableOffset {
		return nil, errors.New("invalid ELF section-name table")
	}
	nameTable := make([]byte, int(nameTableSize))
	if _, err := file.ReadAt(nameTable, int64(nameTableOffset)); err != nil {
		return nil, err
	}
	for index := uint64(0); index < sectionCount; index++ {
		sectionHeader, err := readSectionHeader(index)
		if err != nil {
			return nil, err
		}
		nameOffset := binary.LittleEndian.Uint32(sectionHeader[0:4])
		if uint64(nameOffset) >= uint64(len(nameTable)) {
			continue
		}
		end := bytes.IndexByte(nameTable[nameOffset:], 0)
		if end < 0 || string(nameTable[nameOffset:uint64(nameOffset)+uint64(end)]) != name {
			continue
		}
		if binary.LittleEndian.Uint32(sectionHeader[4:8]) == 8 { // SHT_NOBITS
			return nil, errors.New("update information section has no file data")
		}
		offset := binary.LittleEndian.Uint64(sectionHeader[24:32])
		size := binary.LittleEndian.Uint64(sectionHeader[32:40])
		if size > uint64(maxSize) || offset > uint64(fileSize) || size > uint64(fileSize)-offset {
			return nil, errors.New("update information section exceeds its limit")
		}
		data := make([]byte, int(size))
		if _, err := file.ReadAt(data, int64(offset)); err != nil {
			return nil, err
		}
		return data, nil
	}
	return nil, errors.New("ELF section not found")
}

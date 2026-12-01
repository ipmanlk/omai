package appimage

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
)

const (
	Type1 Type = 1
	Type2 Type = 2

	AMD64 Architecture = "amd64"
	ARM64 Architecture = "arm64"

	appImageHeaderOffset   = 8
	elf64HeaderSize        = 64
	elf64ProgramHeaderLen  = 56
	elf64SectionHeaderLen  = 64
	isoVolumeDescriptor    = 16 * 2048
	maxSquashFSSeek        = 1 << 20
	squashFSSuperblockSize = 96
)

type Type uint8

func (value Type) String() string {
	switch value {
	case Type1:
		return "Type 1"
	case Type2:
		return "Type 2"
	default:
		return fmt.Sprintf("Type %d", value)
	}
}

type Architecture string

// Image contains bounded format information that can be read without
// executing the AppImage runtime or payload.
type Image struct {
	Type              Type
	Architecture      Architecture
	Size              int64
	SquashFSOffset    int64
	UpdateInformation string
	Metadata          Metadata
}

// Inspect validates the ELF/AppImage headers and the filesystem signature
// required by the supported Type 1 and Type 2 formats.
func Inspect(path string) (Image, error) {
	file, err := os.Open(path)
	if err != nil {
		return Image{}, fmt.Errorf("open AppImage %q: %w", path, err)
	}
	defer file.Close()

	info, err := file.Stat()
	if err != nil {
		return Image{}, fmt.Errorf("stat AppImage %q: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return Image{}, fmt.Errorf("AppImage %q is not a regular file", path)
	}
	if info.Size() < elf64HeaderSize {
		return Image{}, fmt.Errorf("AppImage %q is too small to contain an ELF64 header", path)
	}

	header := make([]byte, elf64HeaderSize)
	if _, err := file.ReadAt(header, 0); err != nil {
		return Image{}, fmt.Errorf("read AppImage header %q: %w", path, err)
	}
	architecture, elfEnd, err := inspectELFHeader(file, header, info.Size())
	if err != nil {
		return Image{}, fmt.Errorf("invalid AppImage %q: %w", path, err)
	}
	if string(header[appImageHeaderOffset:appImageHeaderOffset+2]) != "AI" {
		return Image{}, fmt.Errorf("file %q does not have the AppImage magic", path)
	}

	imageType := Type(header[appImageHeaderOffset+2])
	metadata := fallbackMetadata(path)
	var squashFSOffset int64
	var updateInformation string
	switch imageType {
	case Type1:
		if err := validateISO9660(file, info.Size()); err != nil {
			return Image{}, fmt.Errorf("invalid Type 1 AppImage %q: %w", path, err)
		}
		updateInformation = readType1UpdateInfo(file, info.Size())
		// Metadata extraction is deliberately best-effort: a valid image with
		// malformed or missing metadata must still be manageable.
		if extracted, err := readISO9660Metadata(file, info.Size(), metadata); err == nil {
			metadata = extracted
		}
	case Type2:
		offset, err := findSquashFS(file, elfEnd, info.Size())
		if err != nil {
			return Image{}, fmt.Errorf("invalid Type 2 AppImage %q: %w", path, err)
		}
		squashFSOffset = offset
		updateInformation = readType2UpdateInfo(file, header, info.Size())
		// Same best-effort policy as Type 1; errors are intentionally ignored.
		if extracted, err := readSquashFSMetadata(file, offset, info.Size(), metadata); err == nil {
			metadata = extracted
		}
	default:
		return Image{}, fmt.Errorf("unsupported AppImage type marker 0x%02x", byte(imageType))
	}

	return Image{
		Type:              imageType,
		Architecture:      architecture,
		Size:              info.Size(),
		SquashFSOffset:    squashFSOffset,
		UpdateInformation: updateInformation,
		Metadata:          metadata,
	}, nil
}

func inspectELFHeader(file *os.File, header []byte, fileSize int64) (Architecture, int64, error) {
	if string(header[:4]) != "\x7fELF" {
		return "", 0, errors.New("missing ELF magic")
	}
	if header[4] != 2 {
		return "", 0, errors.New("only 64-bit ELF AppImages are supported")
	}
	if header[5] != 1 {
		return "", 0, errors.New("only little-endian ELF AppImages are supported")
	}
	if header[6] != 1 {
		return "", 0, errors.New("unsupported ELF header version")
	}
	headerSize := uint64(binary.LittleEndian.Uint16(header[52:54]))
	if headerSize < elf64HeaderSize || headerSize > uint64(fileSize) {
		return "", 0, errors.New("invalid ELF header size")
	}

	var architecture Architecture
	switch machine := binary.LittleEndian.Uint16(header[18:20]); machine {
	case 62: // EM_X86_64
		architecture = AMD64
	case 183: // EM_AARCH64
		architecture = ARM64
	default:
		return "", 0, fmt.Errorf("unsupported ELF architecture %d; supported architectures are amd64 and arm64", machine)
	}

	switch elfType := binary.LittleEndian.Uint16(header[16:18]); elfType {
	case 2, 3: // ET_EXEC, ET_DYN
	default:
		return "", 0, fmt.Errorf("ELF file type %d is not executable", elfType)
	}
	if binary.LittleEndian.Uint32(header[20:24]) != 1 {
		return "", 0, errors.New("invalid ELF executable version")
	}

	programEntrySize := uint64(binary.LittleEndian.Uint16(header[54:56]))
	programCount := uint64(binary.LittleEndian.Uint16(header[56:58]))
	if programCount == 0 || programCount == 0xffff || programCount > 4096 {
		return "", 0, errors.New("ELF executable has no supported program-header table")
	}
	if programEntrySize < elf64ProgramHeaderLen {
		return "", 0, errors.New("invalid ELF program-header entry size")
	}
	programEnd, err := inspectProgramHeaders(file, fileSize, header)
	if err != nil {
		return "", 0, fmt.Errorf("invalid ELF program-header table: %w", err)
	}

	end := max(headerSize, programEnd)

	// Section tables often extend beyond loadable segments and can precede the
	// appended Type 2 filesystem, so include their validated extent as well.
	sectionEnd, err := inspectSectionHeaders(file, fileSize, header)
	if err != nil {
		return "", 0, fmt.Errorf("invalid ELF section-header table: %w", err)
	}
	end = max(end, sectionEnd)
	return architecture, int64(end), nil
}

func inspectProgramHeaders(file *os.File, fileSize int64, header []byte) (uint64, error) {
	offset := binary.LittleEndian.Uint64(header[32:40])
	entrySize := uint64(binary.LittleEndian.Uint16(header[54:56]))
	count := uint64(binary.LittleEndian.Uint16(header[56:58]))
	end, err := tableEnd(offset, entrySize, count, fileSize)
	if err != nil {
		return 0, err
	}
	for index := uint64(0); index < count; index++ {
		entry := make([]byte, elf64ProgramHeaderLen)
		entryOffset := offset + index*entrySize
		if _, err := file.ReadAt(entry, int64(entryOffset)); err != nil {
			return 0, err
		}
		segmentOffset := binary.LittleEndian.Uint64(entry[8:16])
		segmentSize := binary.LittleEndian.Uint64(entry[32:40])
		if segmentOffset > uint64(fileSize) || segmentSize > uint64(fileSize)-segmentOffset {
			return 0, errors.New("ELF segment extends beyond the file")
		}
		end = max(end, segmentOffset+segmentSize)
	}
	return end, nil
}

func inspectSectionHeaders(file *os.File, fileSize int64, header []byte) (uint64, error) {
	offset := binary.LittleEndian.Uint64(header[40:48])
	entrySize := uint64(binary.LittleEndian.Uint16(header[58:60]))
	count := uint64(binary.LittleEndian.Uint16(header[60:62]))
	if offset == 0 {
		if count != 0 {
			return 0, errors.New("section count is set without a section table")
		}
		return 0, nil
	}
	if entrySize < elf64SectionHeaderLen {
		return 0, errors.New("invalid ELF section-header entry size")
	}
	if count == 0 {
		if _, err := tableEnd(offset, entrySize, 1, fileSize); err != nil {
			return 0, err
		}
		first := make([]byte, elf64SectionHeaderLen)
		if _, err := file.ReadAt(first, int64(offset)); err != nil {
			return 0, err
		}
		count = binary.LittleEndian.Uint64(first[32:40])
	}
	if count == 0 || count > 65535 {
		return 0, errors.New("unsupported ELF section count")
	}
	end, err := tableEnd(offset, entrySize, count, fileSize)
	if err != nil {
		return 0, err
	}
	for index := uint64(0); index < count; index++ {
		entry := make([]byte, elf64SectionHeaderLen)
		entryOffset := offset + index*entrySize
		if _, err := file.ReadAt(entry, int64(entryOffset)); err != nil {
			return 0, err
		}
		if binary.LittleEndian.Uint32(entry[4:8]) == 8 { // SHT_NOBITS
			continue
		}
		sectionOffset := binary.LittleEndian.Uint64(entry[24:32])
		sectionSize := binary.LittleEndian.Uint64(entry[32:40])
		if sectionOffset > uint64(fileSize) || sectionSize > uint64(fileSize)-sectionOffset {
			return 0, errors.New("ELF section extends beyond the file")
		}
		end = max(end, sectionOffset+sectionSize)
	}
	return end, nil
}

func tableEnd(offset, entrySize, count uint64, fileSize int64) (uint64, error) {
	if offset > uint64(fileSize) || entrySize == 0 {
		return 0, errors.New("table starts outside the file")
	}
	if count > (uint64(fileSize)-offset)/entrySize {
		return 0, errors.New("table extends beyond the file")
	}
	return offset + entrySize*count, nil
}

func validateISO9660(file *os.File, fileSize int64) error {
	var descriptor [isoLogicalBlockSize]byte
	if fileSize < isoVolumeDescriptor+int64(len(descriptor)) {
		return errors.New("ISO 9660 primary volume descriptor is missing")
	}
	if _, err := file.ReadAt(descriptor[:], isoVolumeDescriptor); err != nil {
		return fmt.Errorf("read ISO 9660 volume descriptor: %w", err)
	}
	if descriptor[0] != 1 || string(descriptor[1:6]) != "CD001" || descriptor[6] != 1 {
		return errors.New("invalid ISO 9660 primary volume descriptor")
	}
	blockSize, err := bothEndian16(descriptor[128:132])
	if err != nil || blockSize != isoLogicalBlockSize {
		return errors.New("invalid ISO 9660 logical block size")
	}
	return nil
}

func findSquashFS(file *os.File, start int64, fileSize int64) (int64, error) {
	if start < 0 || start > fileSize {
		return 0, errors.New("invalid ELF extent")
	}
	limit := min(fileSize-int64(squashFSSuperblockSize), start+maxSquashFSSeek)
	if limit < start {
		return 0, errors.New("appended SquashFS filesystem is missing")
	}
	buffer := make([]byte, 64*1024+squashFSSuperblockSize-1)
	for offset := start; offset <= limit; {
		readLength := min(int64(len(buffer)), fileSize-offset)
		if readLength <= 0 {
			break
		}
		n, err := file.ReadAt(buffer[:readLength], offset)
		if err != nil && !errors.Is(err, io.EOF) {
			return 0, fmt.Errorf("read appended filesystem: %w", err)
		}
		window := buffer[:n]
		for position := 0; position+4 <= len(window); {
			match := indexMagic(window[position:], "hsqs")
			if match < 0 {
				break
			}
			candidate := offset + int64(position+match)
			var superblock [squashFSSuperblockSize]byte
			if _, err := file.ReadAt(superblock[:], candidate); err == nil && validSquashFSSuperblock(superblock[:], candidate, fileSize) {
				return candidate, nil
			}
			position += match + 1
		}
		if offset+int64(n) >= fileSize {
			break
		}
		advance := n - (squashFSSuperblockSize - 1)
		if advance <= 0 {
			break
		}
		offset += int64(advance)
	}
	return 0, errors.New("appended SquashFS filesystem is missing or invalid")
}

func indexMagic(data []byte, magic string) int {
	for index := 0; index+len(magic) <= len(data); index++ {
		if string(data[index:index+len(magic)]) == magic {
			return index
		}
	}
	return -1
}

func validSquashFSSuperblock(data []byte, offset, fileSize int64) bool {
	if len(data) < squashFSSuperblockSize || string(data[:4]) != "hsqs" {
		return false
	}
	blockSize := binary.LittleEndian.Uint32(data[12:16])
	major := binary.LittleEndian.Uint16(data[28:30])
	minor := binary.LittleEndian.Uint16(data[30:32])
	bytesUsed := binary.LittleEndian.Uint64(data[40:48])
	if major != 4 || minor > 0 || blockSize < 4096 || blockSize > 1<<20 || blockSize&(blockSize-1) != 0 {
		return false
	}
	return bytesUsed >= squashFSSuperblockSize && bytesUsed <= uint64(fileSize-offset)
}

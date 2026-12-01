package appimage

import (
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path"
	"strconv"
	"strings"
)

const (
	isoLogicalBlockSize = 2048
	maxISOFileBytes     = 8 << 20
	maxISORecords       = 4096
)

type iso9660Archive struct {
	file      *os.File
	fileSize  int64
	blockSize uint64
	root      isoRecord
}

type isoRecord struct {
	name            string
	offset          uint64
	size            uint64
	isDirectory     bool
	multiExtent     bool
	extendedAttrLen uint8
}

func readISO9660Metadata(file *os.File, fileSize int64, fallback Metadata) (Metadata, error) {
	archive, err := openISO9660Archive(file, fileSize)
	if err != nil {
		return fallback, err
	}
	return readArchiveMetadata(archive, fallback)
}

func openISO9660Archive(file *os.File, fileSize int64) (iso9660Archive, error) {
	if err := validateISO9660(file, fileSize); err != nil {
		return iso9660Archive{}, err
	}
	var descriptor [isoLogicalBlockSize]byte
	if _, err := file.ReadAt(descriptor[:], isoVolumeDescriptor); err != nil {
		return iso9660Archive{}, fmt.Errorf("read ISO 9660 primary volume descriptor: %w", err)
	}
	blockSize, err := bothEndian16(descriptor[128:132])
	if err != nil || blockSize != isoLogicalBlockSize {
		return iso9660Archive{}, errors.New("unsupported ISO 9660 logical block size")
	}
	root, err := parseISORecord(descriptor[156:])
	if err != nil {
		return iso9660Archive{}, fmt.Errorf("invalid ISO 9660 root directory record: %w", err)
	}
	if !root.isDirectory || root.name != "." {
		return iso9660Archive{}, errors.New("ISO 9660 root record is not a directory")
	}
	archive := iso9660Archive{
		file:      file,
		fileSize:  fileSize,
		blockSize: uint64(blockSize),
		root:      root,
	}
	if err := archive.validateRecord(root); err != nil {
		return iso9660Archive{}, err
	}
	return archive, nil
}

func (archive iso9660Archive) ListDir(name string) ([]archiveEntry, error) {
	record, err := archive.lookup(name)
	if err != nil {
		return nil, err
	}
	records, err := archive.readRecords(record)
	if err != nil {
		return nil, fmt.Errorf("read ISO 9660 directory %q: %w", name, err)
	}
	result := make([]archiveEntry, 0, len(records))
	for _, entry := range records {
		result = append(result, archiveEntry{
			name:        entry.name,
			isRegular:   !entry.isDirectory && !entry.multiExtent,
			isDirectory: entry.isDirectory,
		})
	}
	return result, nil
}

func (archive iso9660Archive) ReadRegularFile(name string, limit int64) ([]byte, error) {
	record, err := archive.lookup(name)
	if err != nil {
		return nil, err
	}
	if record.isDirectory {
		return nil, fmt.Errorf("ISO 9660 path %q is not a regular file", name)
	}
	if record.multiExtent {
		return nil, fmt.Errorf("ISO 9660 file %q uses unsupported multi-extent storage", name)
	}
	if record.size > uint64(limit) {
		return nil, fmt.Errorf("ISO 9660 file %q exceeds the %d-byte metadata limit", name, limit)
	}
	offset, err := archive.recordOffset(record)
	if err != nil {
		return nil, err
	}
	data := make([]byte, int(record.size))
	if _, err := archive.file.ReadAt(data, int64(offset)); err != nil {
		return nil, fmt.Errorf("read ISO 9660 file %q: %w", name, err)
	}
	return data, nil
}

func (archive iso9660Archive) lookup(name string) (isoRecord, error) {
	trimmed := strings.TrimPrefix(name, "/")
	for _, component := range strings.Split(trimmed, "/") {
		if component == ".." || strings.ContainsRune(component, '\\') {
			return isoRecord{}, fmt.Errorf("invalid ISO 9660 path %q", name)
		}
	}
	clean := path.Clean("/" + trimmed)
	if clean == "/" || clean == "/." {
		return archive.root, nil
	}
	current := archive.root
	for _, component := range strings.Split(strings.TrimPrefix(clean, "/"), "/") {
		if component == "" || component == "." || component == ".." || strings.ContainsRune(component, '\\') {
			return isoRecord{}, fmt.Errorf("invalid ISO 9660 path %q", name)
		}
		entries, err := archive.readRecords(current)
		if err != nil {
			return isoRecord{}, err
		}
		found := false
		for _, entry := range entries {
			if strings.EqualFold(entry.name, component) {
				current = entry
				found = true
				break
			}
		}
		if !found {
			return isoRecord{}, fmt.Errorf("ISO 9660 path %q does not exist", name)
		}
	}
	return current, nil
}

func (archive iso9660Archive) readRecords(record isoRecord) ([]isoRecord, error) {
	if !record.isDirectory {
		return nil, errors.New("ISO 9660 path component is not a directory")
	}
	if record.size > maxISOFileBytes {
		return nil, errors.New("ISO 9660 directory exceeds the metadata size limit")
	}
	data := make([]byte, int(record.size))
	offset, err := archive.recordOffset(record)
	if err != nil {
		return nil, err
	}
	if _, err := archive.file.ReadAt(data, int64(offset)); err != nil {
		return nil, err
	}
	var result []isoRecord
	for position := 0; position < len(data); {
		blockPosition := position % int(archive.blockSize)
		if data[position] == 0 {
			position += int(archive.blockSize) - blockPosition
			continue
		}
		recordLength := int(data[position])
		if recordLength < 34 || recordLength > len(data)-position || recordLength > int(archive.blockSize)-blockPosition {
			return nil, fmt.Errorf("invalid ISO 9660 directory record at byte %d", position)
		}
		child, err := parseISORecord(data[position : position+recordLength])
		if err != nil {
			return nil, err
		}
		if child.name != "." && child.name != ".." {
			if err := archive.validateRecord(child); err != nil {
				return nil, err
			}
			if len(result) == maxISORecords {
				return nil, errors.New("ISO 9660 directory has too many entries")
			}
			result = append(result, child)
		}
		position += recordLength
	}
	return result, nil
}

func parseISORecord(data []byte) (isoRecord, error) {
	var result isoRecord
	if len(data) < 34 || int(data[0]) > len(data) {
		return result, errors.New("record is truncated")
	}
	recordLength := int(data[0])
	if recordLength < 34 {
		return result, errors.New("record is too short")
	}
	data = data[:recordLength]
	nameLength := int(data[32])
	if nameLength == 0 || 33+nameLength > len(data) {
		return result, errors.New("record has an invalid identifier length")
	}
	extent, err := bothEndian32(data[2:10])
	if err != nil {
		return result, fmt.Errorf("invalid extent location: %w", err)
	}
	size, err := bothEndian32(data[10:18])
	if err != nil {
		return result, fmt.Errorf("invalid data length: %w", err)
	}
	result = isoRecord{
		name:            normalizeISOName(data[33 : 33+nameLength]),
		offset:          uint64(extent),
		size:            uint64(size),
		isDirectory:     data[25]&0x02 != 0,
		multiExtent:     data[25]&0x80 != 0,
		extendedAttrLen: data[1],
	}
	return result, nil
}

func normalizeISOName(raw []byte) string {
	if len(raw) == 1 && raw[0] == 0 {
		return "."
	}
	if len(raw) == 1 && raw[0] == 1 {
		return ".."
	}
	name := string(raw)
	if version := strings.LastIndexByte(name, ';'); version >= 0 && version+1 < len(name) {
		if _, err := strconv.ParseUint(name[version+1:], 10, 32); err == nil {
			name = name[:version]
		}
	}
	return strings.TrimSuffix(name, ".")
}

func (archive iso9660Archive) recordOffset(record isoRecord) (uint64, error) {
	if record.offset > math.MaxUint64/archive.blockSize {
		return 0, errors.New("ISO 9660 extent overflows")
	}
	offset := record.offset * archive.blockSize
	extendedAttrOffset := uint64(record.extendedAttrLen) * archive.blockSize
	if offset > math.MaxUint64-extendedAttrOffset {
		return 0, errors.New("ISO 9660 extended attribute extent overflows")
	}
	offset += extendedAttrOffset
	if offset > uint64(archive.fileSize) || record.size > uint64(archive.fileSize)-offset {
		return 0, errors.New("ISO 9660 record extends beyond the AppImage")
	}
	return offset, nil
}

func (archive iso9660Archive) validateRecord(record isoRecord) error {
	_, err := archive.recordOffset(record)
	return err
}

func bothEndian16(data []byte) (uint16, error) {
	if len(data) < 4 {
		return 0, io.ErrUnexpectedEOF
	}
	little := uint16(data[0]) | uint16(data[1])<<8
	big := uint16(data[2])<<8 | uint16(data[3])
	if little != big {
		return 0, errors.New("little- and big-endian values differ")
	}
	return little, nil
}

func bothEndian32(data []byte) (uint32, error) {
	if len(data) < 8 {
		return 0, io.ErrUnexpectedEOF
	}
	little := uint32(data[0]) | uint32(data[1])<<8 | uint32(data[2])<<16 | uint32(data[3])<<24
	big := uint32(data[4])<<24 | uint32(data[5])<<16 | uint32(data[6])<<8 | uint32(data[7])
	if little != big {
		return 0, errors.New("little- and big-endian values differ")
	}
	return little, nil
}

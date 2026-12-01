package appimage

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/go-filesystems/squashfs"
)

func TestInspectRecognizesType2AndHostArchitecture(t *testing.T) {
	path := makeAppImageFixture(t, Type2, true)
	image, err := Inspect(path)
	if err != nil {
		t.Fatalf("Inspect() error = %v", err)
	}
	if image.Type != Type2 {
		t.Errorf("image type = %v, want Type2", image.Type)
	}
	wantArch := Architecture(runtime.GOARCH)
	if image.Architecture != wantArch {
		t.Errorf("architecture = %q, want %q", image.Architecture, wantArch)
	}
	if image.Size <= 0 {
		t.Errorf("size = %d, want a positive size", image.Size)
	}
}

func TestInspectRecognizesType1WithISO9660Descriptor(t *testing.T) {
	path := makeAppImageFixture(t, Type1, true)
	file, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	updateInfo := "zsync|https://updates.example/app.zsync"
	if _, err := file.WriteAt([]byte(updateInfo+"\x00"), isoVolumeDescriptor+883); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	image, err := Inspect(path)
	if err != nil {
		t.Fatalf("Inspect() error = %v", err)
	}
	if image.Type != Type1 {
		t.Errorf("image type = %v, want Type1", image.Type)
	}
	if image.UpdateInformation != updateInfo {
		t.Errorf("update information = %q, want %q", image.UpdateInformation, updateInfo)
	}
}

func TestInspectRejectsNonAppImageAndInvalidType1(t *testing.T) {
	path := filepath.Join(t.TempDir(), "plain-file")
	if err := os.WriteFile(path, []byte("not an executable"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Inspect(path); err == nil {
		t.Fatal("Inspect() error = nil, want invalid-image error")
	}

	path = makeAppImageFixture(t, Type1, false)
	if _, err := Inspect(path); err == nil {
		t.Fatal("Inspect() error = nil, want missing ISO descriptor error")
	}
}

func TestInspectRejectsUnsupportedArchitecture(t *testing.T) {
	path := makeAppImageFixture(t, Type2, true)
	file, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	var machine [2]byte
	binary.LittleEndian.PutUint16(machine[:], 3) // EM_386
	if _, err := file.WriteAt(machine[:], 18); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := Inspect(path); err == nil {
		t.Fatal("Inspect() error = nil, want unsupported-architecture error")
	}
}

func TestReadELFSectionExtractsBoundedUpdateInformation(t *testing.T) {
	const (
		sectionTableOffset = 64
		sectionEntrySize   = 64
		sectionCount       = 3
	)
	stringTable := []byte("\x00.shstrtab\x00.upd_info\x00")
	updateInfo := []byte("zsync|https://updates.example/app.zsync\x00")
	stringTableOffset := uint64(sectionTableOffset + sectionEntrySize*sectionCount)
	updateInfoOffset := stringTableOffset + uint64(len(stringTable))

	data := make([]byte, updateInfoOffset+uint64(len(updateInfo)))
	copy(data[stringTableOffset:], stringTable)
	copy(data[updateInfoOffset:], updateInfo)
	header := data[:elf64HeaderSize]
	binary.LittleEndian.PutUint64(header[40:48], sectionTableOffset)
	binary.LittleEndian.PutUint16(header[58:60], sectionEntrySize)
	binary.LittleEndian.PutUint16(header[60:62], sectionCount)
	binary.LittleEndian.PutUint16(header[62:64], 1)

	stringTableHeader := data[sectionTableOffset+sectionEntrySize : sectionTableOffset+2*sectionEntrySize]
	binary.LittleEndian.PutUint32(stringTableHeader[0:4], 1)
	binary.LittleEndian.PutUint32(stringTableHeader[4:8], 3) // SHT_STRTAB
	binary.LittleEndian.PutUint64(stringTableHeader[24:32], stringTableOffset)
	binary.LittleEndian.PutUint64(stringTableHeader[32:40], uint64(len(stringTable)))

	updateHeader := data[sectionTableOffset+2*sectionEntrySize : sectionTableOffset+3*sectionEntrySize]
	binary.LittleEndian.PutUint32(updateHeader[0:4], 11)
	binary.LittleEndian.PutUint32(updateHeader[4:8], 1) // SHT_PROGBITS
	binary.LittleEndian.PutUint64(updateHeader[24:32], updateInfoOffset)
	binary.LittleEndian.PutUint64(updateHeader[32:40], uint64(len(updateInfo)))

	path := filepath.Join(t.TempDir(), "elf-with-update-info")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()

	section, err := readELFSection(file, header, int64(len(data)), ".upd_info", maxUpdateInfoBytes)
	if err != nil {
		t.Fatalf("readELFSection() error = %v", err)
	}
	if got := cleanUpdateInformation(section); got != "zsync|https://updates.example/app.zsync" {
		t.Errorf("update information = %q, want zsync URL", got)
	}
	if _, err := readELFSection(file, header, int64(len(data)), ".upd_info", 8); err == nil {
		t.Fatal("readELFSection() error = nil, want size-limit error")
	}
}

func makeAppImageFixture(t *testing.T, imageType Type, withFilesystem bool) string {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(executable)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) < 64 {
		t.Fatal("test executable is too small to contain an ELF64 header")
	}
	copy(data[8:11], []byte{'A', 'I', byte(imageType)})

	if imageType == Type1 {
		const volumeDescriptorOffset = 16 * 2048
		if len(data) < volumeDescriptorOffset+isoLogicalBlockSize {
			data = append(data, make([]byte, volumeDescriptorOffset+isoLogicalBlockSize-len(data))...)
		}
		if withFilesystem {
			copy(data[volumeDescriptorOffset:volumeDescriptorOffset+7], []byte{1, 'C', 'D', '0', '0', '1', 1})
			binary.LittleEndian.PutUint16(data[volumeDescriptorOffset+128:volumeDescriptorOffset+130], isoLogicalBlockSize)
			binary.BigEndian.PutUint16(data[volumeDescriptorOffset+130:volumeDescriptorOffset+132], isoLogicalBlockSize)
		}
	} else if imageType == Type2 && withFilesystem {
		root := t.TempDir()
		if err := os.WriteFile(filepath.Join(root, "AppRun"), []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		squashPath := filepath.Join(t.TempDir(), "filesystem.squashfs")
		if err := squashfs.BuildFromDir(squashPath, root, squashfs.BuildOptions{Uncompressed: true}); err != nil {
			t.Fatalf("build test SquashFS: %v", err)
		}
		squashData, err := os.ReadFile(squashPath)
		if err != nil {
			t.Fatal(err)
		}
		data = append(data, squashData...)
	}

	path := filepath.Join(t.TempDir(), "fixture.AppImage")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

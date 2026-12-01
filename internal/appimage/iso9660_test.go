package appimage

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func TestInspectReadsType1MetadataWithoutExecutingAppRun(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "type1-payload-executed")
	path := makeType1ImageWithFiles(t, "Legacy.AppImage", map[string][]byte{
		"OldEditor.desktop": []byte(strings.Join([]string{
			"[Desktop Entry]",
			"Name=Legacy Editor",
			"Comment=ISO metadata",
			"Icon=old-editor",
			"X-AppImage-Name=org.example.LegacyEditor",
			"Terminal=false",
			"",
		}, "\n")),
		"old-editor.png": tinyPNG(t),
		"AppRun":         []byte("#!/bin/sh\n/bin/touch " + marker + "\n"),
		"usr/share/metainfo/org.example.LegacyEditor.metainfo.xml": []byte(
			`<component type="desktop-application"><id>org.example.LegacyEditor</id><name>Legacy AppStream Name</name><releases><release version="3.4.5"/></releases></component>`,
		),
	})

	image, err := Inspect(path)
	if err != nil {
		t.Fatalf("Inspect() error = %v", err)
	}
	if image.Type != Type1 {
		t.Errorf("image type = %v, want Type1", image.Type)
	}
	if image.Metadata.DisplayName != "Legacy Editor" {
		t.Errorf("display name = %q, want Legacy Editor", image.Metadata.DisplayName)
	}
	if image.Metadata.DesktopFileID != "OldEditor.desktop" {
		t.Errorf("desktop file ID = %q, want ISO-normalized ID", image.Metadata.DesktopFileID)
	}
	if image.Metadata.AppStreamID != "org.example.LegacyEditor" {
		t.Errorf("AppStream ID = %q, want org.example.LegacyEditor", image.Metadata.AppStreamID)
	}
	if image.Metadata.Version != "3.4.5" {
		t.Errorf("version = %q, want 3.4.5", image.Metadata.Version)
	}
	if image.Metadata.IconName != "old-editor" || len(image.Metadata.IconData) == 0 {
		t.Errorf("icon = (%q, %d bytes), want extracted old-editor PNG", image.Metadata.IconName, len(image.Metadata.IconData))
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Errorf("AppRun executed during inspection; marker stat error = %v", err)
	}
}

type isoFixtureNode struct {
	name     string
	fileData []byte
	children map[string]*isoFixtureNode
	extent   uint32
	size     uint32
}

func makeType1ImageWithFiles(t *testing.T, name string, files map[string][]byte) string {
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
	copy(data[8:11], []byte{'A', 'I', byte(Type1)})

	root := &isoFixtureNode{name: "", children: make(map[string]*isoFixtureNode)}
	for filePath, contents := range files {
		components := strings.Split(filepath.ToSlash(filePath), "/")
		current := root
		for _, component := range components[:len(components)-1] {
			if current.children[component] == nil {
				current.children[component] = &isoFixtureNode{
					name:     component,
					children: make(map[string]*isoFixtureNode),
				}
			}
			current = current.children[component]
		}
		fileName := components[len(components)-1]
		current.children[fileName] = &isoFixtureNode{name: fileName, fileData: contents}
	}
	calculateISOFixtureDirectorySizes(root)

	baseSector := uint32((len(data) + isoLogicalBlockSize - 1) / isoLogicalBlockSize)
	nextSector := baseSector
	directories := collectISOFixtureDirectories(root)
	for _, directory := range directories {
		directory.extent = nextSector
		nextSector += directory.size / isoLogicalBlockSize
	}
	filesInTree := collectISOFixtureFiles(root)
	for _, file := range filesInTree {
		file.extent = nextSector
		file.size = uint32(len(file.fileData))
		blocks := (file.size + isoLogicalBlockSize - 1) / isoLogicalBlockSize
		if blocks == 0 {
			blocks = 1
		}
		nextSector += blocks
	}

	data = append(data, make([]byte, int(baseSector)*isoLogicalBlockSize-len(data))...)
	totalSize := int(nextSector) * isoLogicalBlockSize
	data = append(data, make([]byte, totalSize-len(data))...)
	for _, directory := range directories {
		contents := make([]byte, directory.size)
		position := 0
		position += copy(contents[position:], makeISOFixtureRecord([]byte{0}, directory, true))
		parent := directory
		if directory != root {
			parent = findISOFixtureParent(root, directory)
		}
		position += copy(contents[position:], makeISOFixtureRecord([]byte{1}, parent, true))
		children := sortedISOFixtureChildren(directory)
		for _, child := range children {
			identifier := []byte(child.name)
			if child.children == nil {
				identifier = append(identifier, ";1"...)
			}
			position += copy(contents[position:], makeISOFixtureRecord(identifier, child, child.children != nil))
		}
		offset := int(directory.extent) * isoLogicalBlockSize
		copy(data[offset:offset+len(contents)], contents)
	}
	for _, file := range filesInTree {
		offset := int(file.extent) * isoLogicalBlockSize
		copy(data[offset:offset+len(file.fileData)], file.fileData)
	}

	const pvdOffset = 16 * isoLogicalBlockSize
	pvd := data[pvdOffset : pvdOffset+isoLogicalBlockSize]
	pvd[0] = 1
	copy(pvd[1:6], "CD001")
	pvd[6] = 1
	putISOFixtureBothEndian32(pvd[80:88], nextSector)
	putISOFixtureBothEndian16(pvd[128:132], isoLogicalBlockSize)
	copy(pvd[156:], makeISOFixtureRecord([]byte{0}, root, true))

	imagePath := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(imagePath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return imagePath
}

func calculateISOFixtureDirectorySizes(directory *isoFixtureNode) {
	length := len(makeISOFixtureRecord([]byte{0}, directory, true)) +
		len(makeISOFixtureRecord([]byte{1}, directory, true))
	for _, child := range directory.children {
		if child.children != nil {
			calculateISOFixtureDirectorySizes(child)
		}
		identifier := []byte(child.name)
		if child.children == nil {
			identifier = append(identifier, ";1"...)
		}
		length += len(makeISOFixtureRecord(identifier, child, child.children != nil))
	}
	directory.size = uint32((length + isoLogicalBlockSize - 1) / isoLogicalBlockSize * isoLogicalBlockSize)
}

func collectISOFixtureDirectories(directory *isoFixtureNode) []*isoFixtureNode {
	result := []*isoFixtureNode{directory}
	for _, child := range sortedISOFixtureChildren(directory) {
		if child.children != nil {
			result = append(result, collectISOFixtureDirectories(child)...)
		}
	}
	return result
}

func collectISOFixtureFiles(directory *isoFixtureNode) []*isoFixtureNode {
	var result []*isoFixtureNode
	for _, child := range sortedISOFixtureChildren(directory) {
		if child.children == nil {
			result = append(result, child)
		} else {
			result = append(result, collectISOFixtureFiles(child)...)
		}
	}
	return result
}

func sortedISOFixtureChildren(directory *isoFixtureNode) []*isoFixtureNode {
	names := make([]string, 0, len(directory.children))
	for name := range directory.children {
		names = append(names, name)
	}
	sort.Strings(names)
	result := make([]*isoFixtureNode, 0, len(names))
	for _, name := range names {
		result = append(result, directory.children[name])
	}
	return result
}

func findISOFixtureParent(root, target *isoFixtureNode) *isoFixtureNode {
	for _, child := range root.children {
		if child == target {
			return root
		}
		if child.children != nil {
			if parent := findISOFixtureParent(child, target); parent != nil {
				return parent
			}
		}
	}
	return nil
}

func makeISOFixtureRecord(identifier []byte, node *isoFixtureNode, directory bool) []byte {
	length := 33 + len(identifier)
	if len(identifier)%2 == 0 {
		length++
	}
	record := make([]byte, length)
	record[0] = byte(length)
	putISOFixtureBothEndian32(record[2:10], node.extent)
	putISOFixtureBothEndian32(record[10:18], node.size)
	if directory {
		record[25] = 0x02
	}
	putISOFixtureBothEndian16(record[28:32], 1)
	record[32] = byte(len(identifier))
	copy(record[33:], identifier)
	return record
}

func putISOFixtureBothEndian16(target []byte, value uint16) {
	binary.LittleEndian.PutUint16(target[:2], value)
	binary.BigEndian.PutUint16(target[2:4], value)
}

func putISOFixtureBothEndian32(target []byte, value uint32) {
	binary.LittleEndian.PutUint32(target[:4], value)
	binary.BigEndian.PutUint32(target[4:8], value)
}

package appimage

import (
	"bytes"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-filesystems/squashfs"
)

func TestInspectReadsSafeApplicationMetadataWithoutExecutingAppRun(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "payload-was-executed")
	desktop := strings.Join([]string{
		"[Desktop Entry]",
		"Type=Application",
		"Name=Editor & Tools",
		"Comment=An editor",
		"Exec=/bin/touch " + marker,
		"Icon=editor-icon",
		"Terminal=true",
		"X-AppImage-Name=org.example.Editor",
		"X-AppImage-Version=1.2.3",
		"X-AppImage-Arch=x86_64",
		"X-AppImage-Integrate=false",
		"",
	}, "\n")
	appstream := `<component type="desktop-application"><id>org.example.Editor</id><releases><release version="2.0.0"/></releases></component>`
	path := makeType2ImageWithFiles(t, "Editor.AppImage", map[string][]byte{
		"AppRun":                                 []byte("#!/bin/sh\n/bin/touch " + marker + "\n"),
		"Editor.desktop":                         []byte(desktop),
		"editor-icon.png":                        tinyPNG(t),
		"usr/share/metainfo/editor.metainfo.xml": []byte(appstream),
	})

	image, err := Inspect(path)
	if err != nil {
		t.Fatalf("Inspect() error = %v", err)
	}
	if image.Metadata.DisplayName != "Editor & Tools" {
		t.Errorf("display name = %q, want %q", image.Metadata.DisplayName, "Editor & Tools")
	}
	if image.Metadata.Comment != "An editor" {
		t.Errorf("comment = %q, want %q", image.Metadata.Comment, "An editor")
	}
	if image.Metadata.DesktopFileID != "Editor.desktop" {
		t.Errorf("desktop file ID = %q, want %q", image.Metadata.DesktopFileID, "Editor.desktop")
	}
	if image.Metadata.AppStreamID != "org.example.Editor" {
		t.Errorf("AppStream ID = %q, want %q", image.Metadata.AppStreamID, "org.example.Editor")
	}
	if image.Metadata.XAppImageName != "org.example.Editor" {
		t.Errorf("X-AppImage-Name = %q, want %q", image.Metadata.XAppImageName, "org.example.Editor")
	}
	if image.Metadata.Version != "2.0.0" {
		t.Errorf("version = %q, want AppStream version %q", image.Metadata.Version, "2.0.0")
	}
	if image.Metadata.ArchitectureHint != "x86_64" {
		t.Errorf("architecture hint = %q, want x86_64", image.Metadata.ArchitectureHint)
	}
	if !image.Metadata.Terminal {
		t.Error("Terminal = false, want true")
	}
	if !image.Metadata.IntegrationOptOut {
		t.Error("IntegrationOptOut = false, want publisher opt-out")
	}
	if image.Metadata.IconName != "editor-icon" {
		t.Errorf("icon name = %q, want editor-icon", image.Metadata.IconName)
	}
	if image.Metadata.IconMIME != "image/png" || len(image.Metadata.IconData) == 0 {
		t.Errorf("icon metadata = (%q, %d bytes), want an extracted PNG", image.Metadata.IconMIME, len(image.Metadata.IconData))
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Errorf("AppRun executed during inspection; marker stat error = %v", err)
	}
}

func TestInspectFallsBackForMalformedOrAbsentMetadata(t *testing.T) {
	path := makeType2ImageWithFiles(t, "Fallback.AppImage", map[string][]byte{
		"Fallback.desktop":                  []byte("[Desktop Entry]\nName=\nTerminal=yes\nIcon=../../outside\n"),
		"AppImageKit/no_desktopintegration": []byte{},
	})
	image, err := Inspect(path)
	if err != nil {
		t.Fatalf("Inspect() error = %v", err)
	}
	if image.Metadata.DisplayName != "Fallback.AppImage" {
		t.Errorf("display name = %q, want filename fallback", image.Metadata.DisplayName)
	}
	if image.Metadata.Terminal {
		t.Error("malformed Terminal value should default to false")
	}
	if image.Metadata.IconName != "application-x-executable" {
		t.Errorf("icon name = %q, want generic icon", image.Metadata.IconName)
	}
	if !image.Metadata.IntegrationOptOut {
		t.Error("AppImageKit opt-out marker was not recognized")
	}
}

func tinyPNG(t *testing.T) []byte {
	t.Helper()
	var output bytes.Buffer
	if err := png.Encode(&output, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	return output.Bytes()
}

func makeType2ImageWithFiles(t *testing.T, name string, files map[string][]byte) string {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(executable)
	if err != nil {
		t.Fatal(err)
	}
	copy(data[8:11], []byte{'A', 'I', byte(Type2)})

	work := t.TempDir()
	root := filepath.Join(work, "AppDir")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	for fileName, contents := range files {
		fullPath := filepath.Join(root, filepath.FromSlash(fileName))
		if err := os.MkdirAll(filepath.Dir(fullPath), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fullPath, contents, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	squashPath := filepath.Join(work, "filesystem.squashfs")
	if err := squashfs.BuildFromDir(squashPath, root, squashfs.BuildOptions{Uncompressed: true}); err != nil {
		t.Fatalf("build test SquashFS: %v", err)
	}
	squashData, err := os.ReadFile(squashPath)
	if err != nil {
		t.Fatal(err)
	}
	data = append(data, squashData...)

	imagePath := filepath.Join(work, name)
	if err := os.WriteFile(imagePath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return imagePath
}

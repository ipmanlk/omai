package manager

import (
	"math"
	"slices"
	"testing"
)

func TestNormalizeAppName(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{name: "appimage suffix", input: "Text Editor.AppImage", want: "texteditor"},
		{name: "space suffix", input: "Text Editor AppImage", want: "texteditor"},
		{name: "separators", input: "libre-office_writer", want: "libreofficewriter"},
		{name: "accented letters", input: "Éditor / Tools", want: "editortools"},
		{name: "accented brand", input: "Café", want: "cafe"},
		{name: "non-latin script", input: "中文 应用", want: "中文应用"},
		{name: "id", input: "org.example.Editor", want: "orgexampleeditor"},
		{name: "versioned filename", input: "Krita-5.2.2-x86_64.AppImage", want: "krita522x8664"},
		{name: "appimage only", input: "AppImage", want: "appimage"},
		{name: "blank", input: " \t\n", want: ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := normalizeAppName(test.input); got != test.want {
				t.Errorf("normalizeAppName(%q) = %q, want %q", test.input, got, test.want)
			}
		})
	}
}

func TestSplitNameWords(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  []string
	}{
		{name: "spaces", input: "Visual Studio Code", want: []string{"visual", "studio", "code"}},
		{name: "camel case", input: "LibreOffice Writer", want: []string{"libre", "office", "writer"}},
		{name: "consecutive capitals", input: "KeePassXC", want: []string{"kee", "pass", "xc"}},
		{name: "single leading letter", input: "qBittorrent", want: []string{"q", "bittorrent"}},
		{name: "separators and digits", input: "RawTherapee-4.0", want: []string{"raw", "therapee", "4", "0"}},
		{name: "appimage suffix", input: "TextEditor.AppImage", want: []string{"text", "editor"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := normalizedNameWords(test.input); !slices.Equal(got, test.want) {
				t.Errorf("normalizedNameWords(%q) = %q, want %q", test.input, got, test.want)
			}
		})
	}
}

func TestNameQueryShortcuts(t *testing.T) {
	tests := []struct {
		name  string
		query string
		want  []string
	}{
		{name: "acronym", query: "GNU Image Manipulation Program", want: []string{"gimp"}},
		{name: "two word query", query: "vs code", want: []string{"vc"}},
		{name: "full name", query: "Visual Studio Code", want: []string{"vsc", "vscode"}},
		{name: "single word", query: "Krita", want: nil},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := newNameQuery(test.query).shortcuts
			for _, want := range test.want {
				if !slices.Contains(got, want) {
					t.Errorf("newNameQuery(%q).shortcuts = %q, want %q", test.query, got, want)
				}
			}
			if test.want == nil && len(got) != 0 {
				t.Errorf("newNameQuery(%q).shortcuts = %q, want none", test.query, got)
			}
		})
	}
}

func TestCandidateNameKeys(t *testing.T) {
	tests := []struct {
		name  string
		value string
		want  []string
	}{
		{
			name:  "visual studio code",
			value: "Visual Studio Code",
			want:  []string{"visualstudiocode", "visual", "studio", "code", "vsc", "vscode"},
		},
		{
			name:  "libreoffice writer",
			value: "LibreOffice Writer",
			want:  []string{"libreofficewriter", "libre", "office", "writer", "lowriter"},
		},
		{
			name:  "two word name",
			value: "Text Editor",
			want:  []string{"texteditor", "text", "editor", "te"},
		},
		{
			name:  "appimage suffix",
			value: "TextEditor.AppImage",
			want:  []string{"texteditor", "text", "editor", "te"},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			keys := candidateNameKeys(test.value)
			texts := make([]string, 0, len(keys))
			for _, key := range keys {
				texts = append(texts, key.text)
			}
			for _, want := range test.want {
				if !slices.Contains(texts, want) {
					t.Errorf("candidateNameKeys(%q) = %q, want key %q", test.value, texts, want)
				}
			}
		})
	}
}

func TestJaroWinklerReferenceValues(t *testing.T) {
	tests := []struct {
		first, second string
		want          float64
	}{
		{first: "martha", second: "marhta", want: 0.9611111111},
		{first: "dixon", second: "dicksonx", want: 0.8133333333},
		{first: "jellyfish", second: "smellyfish", want: 0.8962962963},
		{first: "dwayne", second: "duane", want: 0.84},
		{first: "editor", second: "editor", want: 1},
		{first: "", second: "", want: 1},
		{first: "", second: "editor", want: 0},
	}
	for _, test := range tests {
		t.Run(test.first+"_"+test.second, func(t *testing.T) {
			got := jaroWinkler(test.first, test.second)
			if math.Abs(got-test.want) > 1e-9 {
				t.Errorf("jaroWinkler(%q, %q) = %.10f, want %.10f",
					test.first, test.second, got, test.want)
			}
		})
	}
}

func TestAppNameScorePrefersExactShortcutOverPrefix(t *testing.T) {
	tests := []struct {
		name  string
		query string
	}{
		{name: "spaced alias", query: "vs code"},
		{name: "unspaced alias", query: "vscode"},
		{name: "acronym", query: "vsc"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			code := appNameScore(test.query, "Visual Studio Code")
			codium := appNameScore(test.query, "VSCodium")
			if code <= codium {
				t.Errorf("appNameScore(%q) = %.3f for Visual Studio Code, %.3f for VSCodium; want VS Code ranked higher",
					test.query, code, codium)
			}
		})
	}
}

func TestAppNameScoreCommonAppImageNames(t *testing.T) {
	tests := []struct {
		name      string
		query     string
		candidate string
		wantMatch bool
	}{
		{name: "exact case insensitive", query: "gimp", candidate: "GIMP", wantMatch: true},
		{name: "short omission", query: "gim", candidate: "GIMP", wantMatch: true},
		{name: "short transposition", query: "gmip", candidate: "GIMP", wantMatch: true},
		{name: "acronym expansion", query: "gnu image manipulation program", candidate: "GIMP", wantMatch: true},
		{name: "short name transposition", query: "vcl", candidate: "VLC media player", wantMatch: true},
		{name: "prefix", query: "vlc media", candidate: "VLC media player", wantMatch: true},
		{name: "missing separator", query: "libreoffice", candidate: "LibreOffice", wantMatch: true},
		{name: "typo", query: "libreofice", candidate: "LibreOffice", wantMatch: true},
		{name: "short typo", query: "firefx", candidate: "Firefox", wantMatch: true},
		{name: "space separated", query: "libre office", candidate: "LibreOffice", wantMatch: true},
		{name: "word", query: "writer", candidate: "LibreOffice Writer", wantMatch: true},
		{name: "word typo", query: "libreofice writer", candidate: "LibreOffice Writer", wantMatch: true},
		{name: "word typo alone", query: "edtor", candidate: "Text Editor", wantMatch: true},
		{name: "camel case", query: "keepass", candidate: "KeePassXC", wantMatch: true},
		{name: "camel case typo", query: "keepasxc", candidate: "KeePassXC", wantMatch: true},
		{name: "leading letter", query: "qbit", candidate: "qBittorrent", wantMatch: true},
		{name: "digit in name", query: "qbitorrent", candidate: "qBittorrent", wantMatch: true},
		{name: "acronym", query: "vsc", candidate: "Visual Studio Code", wantMatch: true},
		{name: "alias", query: "vscode", candidate: "Visual Studio Code", wantMatch: true},
		{name: "spaced alias", query: "vs code", candidate: "Visual Studio Code", wantMatch: true},
		{name: "abbreviation", query: "obs", candidate: "OBS Studio", wantMatch: true},
		{name: "version suffix", query: "krita 5", candidate: "Krita", wantMatch: true},
		{name: "versioned filename", query: "krita-5.2.2-x86_64", candidate: "Krita", wantMatch: true},
		{name: "versioned fallback", query: "firefox", candidate: "Firefox-128.0-x86_64.AppImage", wantMatch: true},
		{name: "realistic libreoffice filename", query: "libreoffice", candidate: "LibreOffice-24.8.2.1-x86_64.AppImage", wantMatch: true},
		{name: "realistic gimp filename", query: "gimp", candidate: "GIMP-2.10.38-x86_64.AppImage", wantMatch: true},
		{name: "realistic vlc filename", query: "vlc", candidate: "VLC-3.0.20-x86_64.AppImage", wantMatch: true},
		{name: "realistic obs filename", query: "obs studio", candidate: "OBS-Studio-30.2.3-x86_64.AppImage", wantMatch: true},
		{name: "realistic keepass filename", query: "keepassxc", candidate: "KeePassXC-2.7.9-x86_64.AppImage", wantMatch: true},
		{name: "realistic qbittorrent filename", query: "qbittorrent", candidate: "qBittorrent-4.6.5-x86_64.AppImage", wantMatch: true},
		{name: "realistic vscodium filename", query: "vscodium", candidate: "VSCodium-1.91.1-x86_64.AppImage", wantMatch: true},
		{name: "realistic telegram filename", query: "telegram", candidate: "Telegram-5.2.3-x86_64.AppImage", wantMatch: true},
		{name: "space in camel case", query: "raw therapee", candidate: "RawTherapee", wantMatch: true},
		{name: "space in compound", query: "hand brake", candidate: "HandBrake", wantMatch: true},
		{name: "suffix word", query: "handbrake-gui", candidate: "HandBrake", wantMatch: true},
		{name: "word order", query: "open shot", candidate: "OpenShot", wantMatch: true},
		{name: "accent folding", query: "cafe editor", candidate: "Café Editor", wantMatch: true},
		{name: "non-latin script", query: "中文应用", candidate: "中文应用", wantMatch: true},
		{name: "unrelated app", query: "gimp", candidate: "Image Viewer", wantMatch: false},
		{name: "similar short app", query: "kate", candidate: "Krita", wantMatch: false},
		{name: "unrelated short app", query: "vim", candidate: "GIMP", wantMatch: false},
		{name: "unrelated mail client", query: "firefox", candidate: "Thunderbird", wantMatch: false},
		{name: "shared prefix but different product", query: "libreoffice", candidate: "LibreWolf", wantMatch: false},
		{name: "similar browser family", query: "chrome", candidate: "Chromium", wantMatch: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := appNameScore(test.query, test.candidate)
			if matched := got >= nameScoreThreshold; matched != test.wantMatch {
				t.Errorf("appNameScore(%q, %q) = %.3f, matched=%t, want %t",
					test.query, test.candidate, got, matched, test.wantMatch)
			}
		})
	}
}

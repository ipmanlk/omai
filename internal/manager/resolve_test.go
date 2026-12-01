package manager

import (
	"slices"
	"strings"
	"testing"

	"omai/internal/config"
	"omai/internal/manifest"
)

func newResolveTestManager(t *testing.T) *Manager {
	t.Helper()
	manager, err := New(t.TempDir(), "", config.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	return manager
}

func installNamedApp(t *testing.T, manager *Manager, name, appID, command string) string {
	t.Helper()
	source := makeNamedManagerAppImage(t, name+".AppImage", appID, "1.0", name, false)
	copySource := true
	result, err := manager.Install(source, InstallOptions{ID: appID, CommandName: command, Copy: &copySource})
	if err != nil {
		t.Fatal(err)
	}
	return result.Manifest.ID
}

func TestResolveAppExactIdentities(t *testing.T) {
	manager := newResolveTestManager(t)
	const appID = "org.example.EditorBinary"
	installNamedApp(t, manager, "Text Editor", appID, "text-editor")

	tests := []struct {
		name  string
		query string
	}{
		{name: "id", query: appID},
		{name: "id segment", query: "EditorBinary"},
		{name: "command", query: "text-editor"},
		{name: "display name", query: "Text Editor"},
		{name: "display name with suffix", query: "Text Editor.AppImage"},
		{name: "case insensitive", query: "TEXT EDITOR"},
		{name: "normalized id", query: "org example editor binary"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			result, err := manager.ResolveApp(test.query)
			if err != nil {
				t.Fatal(err)
			}
			if result.Outcome != ResolveExact || result.ID != appID {
				t.Fatalf("ResolveApp(%q) = %#v, want exact ID %q", test.query, result, appID)
			}
		})
	}
}

func TestResolveAppFoldsAccentsAndPreservesUnicode(t *testing.T) {
	manager := newResolveTestManager(t)
	cafeID := installNamedApp(t, manager, "Café Editor", "org.example.Cafe", "cafe-editor")
	chineseID := installNamedApp(t, manager, "中文应用", "org.example.Zhongwen", "zhongwen")

	tests := []struct {
		name   string
		query  string
		wantID string
	}{
		{name: "accent folded", query: "cafe editor", wantID: cafeID},
		{name: "unicode", query: "中文 应用", wantID: chineseID},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			result, err := manager.ResolveApp(test.query)
			if err != nil {
				t.Fatal(err)
			}
			if result.Outcome != ResolveExact || result.ID != test.wantID {
				t.Fatalf("ResolveApp(%q) = %#v, want exact ID %q", test.query, result, test.wantID)
			}
		})
	}
}

func TestResolveAppFuzzyCommonNames(t *testing.T) {
	manager := newResolveTestManager(t)
	vlcID := installNamedApp(t, manager, "VLC media player", "org.videolan.VLC", "vlc")
	codeID := installNamedApp(t, manager, "Visual Studio Code", "com.visualstudio.code", "code")
	kritaID := installNamedApp(t, manager, "Krita", "org.kde.krita", "krita")
	editorID := installNamedApp(t, manager, "Text Editor", "org.example.TextEditor", "text-editor")
	writerID := installNamedApp(t, manager, "LibreOffice Writer", "org.libreoffice.LO", "libreoffice-writer")

	tests := []struct {
		name  string
		query string
		want  string
	}{
		{name: "short transposition", query: "vcl", want: vlcID},
		{name: "alias", query: "vscode", want: codeID},
		{name: "spaced alias", query: "vs code", want: codeID},
		{name: "word typo", query: "edtor", want: editorID},
		{name: "version suffix", query: "krita 5", want: kritaID},
		{name: "word", query: "writer", want: writerID},
		{name: "multi-word typo", query: "libreofice writer", want: writerID},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			result, err := manager.ResolveApp(test.query)
			if err != nil {
				t.Fatal(err)
			}
			if result.Outcome != ResolveFuzzy || result.ID != test.want {
				t.Fatalf("ResolveApp(%q) = %#v, want fuzzy ID %q", test.query, result, test.want)
			}
		})
	}
}

func TestResolveAppExactCommandWinsOverFuzzyName(t *testing.T) {
	manager := newResolveTestManager(t)
	codeID := installNamedApp(t, manager, "Code", "org.example.Code", "code")
	installNamedApp(t, manager, "Visual Studio Code", "com.visualstudio.code", "vscode")

	result, err := manager.ResolveApp("code")
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != ResolveExact || result.ID != codeID {
		t.Fatalf("ResolveApp(code) = %#v, want exact command match %q", result, codeID)
	}
}

func TestResolveAppAmbiguousNames(t *testing.T) {
	manager := newResolveTestManager(t)
	installNamedApp(t, manager, "Text Editor", "org.example.TextEditor", "text-editor")
	installNamedApp(t, manager, "Text Editor Pro", "org.example.TextEditorPro", "text-editor-pro")

	for _, query := range []string{"text ed", "editor"} {
		t.Run(query, func(t *testing.T) {
			result, err := manager.ResolveApp(query)
			if err != nil {
				t.Fatal(err)
			}
			if result.Outcome != ResolveAmbiguous || result.ID != "" || len(result.Candidates) < 2 {
				t.Fatalf("ResolveApp(%q) = %#v, want ambiguous candidates without an ID", query, result)
			}
		})
	}
}

func TestResolveAppDuplicateDisplayNamesAreAmbiguous(t *testing.T) {
	manager := newResolveTestManager(t)
	installNamedApp(t, manager, "Editor", "org.example.First", "first-editor")
	installNamedApp(t, manager, "Editor", "org.example.Second", "second-editor")

	result, err := manager.ResolveApp("editor")
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != ResolveAmbiguous || len(result.Candidates) != 2 {
		t.Fatalf("ResolveApp(duplicate display name) = %#v, want ambiguous", result)
	}
}

func TestResolveAppNoMatchIncludesSuggestions(t *testing.T) {
	manager := newResolveTestManager(t)
	libreWolfID := installNamedApp(t, manager, "LibreWolf", "org.mozilla.LibreWolf", "librewolf")

	result, err := manager.ResolveApp("libreoffice")
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != ResolveNoMatch || result.ID != "" {
		t.Fatalf("ResolveApp(libreoffice) = %#v, want no match", result)
	}
	candidate, ok := result.Best()
	if !ok || candidate.ID != libreWolfID {
		t.Fatalf("ResolveApp(libreoffice) suggestions = %#v, want LibreWolf", result.Candidates)
	}

	none, err := manager.ResolveApp("completely unrelated app")
	if err != nil {
		t.Fatal(err)
	}
	if none.Outcome != ResolveNoMatch || none.ID != "" {
		t.Fatalf("ResolveApp(unrelated) = %#v, want no match", none)
	}
}

func TestResolveAppEmptyQuery(t *testing.T) {
	manager := newResolveTestManager(t)
	installNamedApp(t, manager, "Text Editor", "org.example.TextEditor", "text-editor")

	result, err := manager.ResolveApp(" \t ")
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != ResolveNoMatch || result.ID != "" {
		t.Fatalf("ResolveApp(blank) = %#v, want no match", result)
	}
}

func TestResolveAppGeneratedIDSegment(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	manager := newResolveTestManager(t)
	appID := installNamedApp(t, manager, "Text Editor", "", "editor")
	if !strings.HasPrefix(appID, "local.text-editor.") {
		t.Fatalf("generated ID = %q, want local.text-editor.*", appID)
	}

	for _, query := range []string{appID, "text-editor"} {
		result, err := manager.ResolveApp(query)
		if err != nil {
			t.Fatal(err)
		}
		if result.Outcome != ResolveExact || result.ID != appID {
			t.Fatalf("ResolveApp(%q) = %#v, want exact generated ID %q", query, result, appID)
		}
	}

	// The readable slug is meaningful even when later metadata no longer
	// matches it, which is the weak-ID-segment path for generated IDs.
	value, err := manager.store.Load(appID)
	if err != nil {
		t.Fatal(err)
	}
	value.DisplayName = "Renamed Atlas"
	if err := manager.store.WriteManifest(value); err != nil {
		t.Fatal(err)
	}
	result, err := manager.ResolveApp("text-editor")
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != ResolveExact || result.ID != appID {
		t.Fatalf("ResolveApp(generated slug) = %#v, want exact generated ID %q", result, appID)
	}
}

func TestAppFuzzyKeysIgnoreGeneratedIDHash(t *testing.T) {
	value := manifest.Manifest{
		ID:          "local.text-editor.0123456789abcdef",
		DisplayName: "Text Editor",
		CommandName: "editor",
	}
	keys := appFuzzyKeys(value)
	texts := make([]string, 0, len(keys))
	for _, key := range keys {
		texts = append(texts, key.text)
	}
	if slices.Contains(texts, "localtexteditor0123456789abcdef") {
		t.Errorf("appFuzzyKeys included the generated ID hash: %q", texts)
	}
	if !slices.Contains(texts, "texteditor") {
		t.Errorf("appFuzzyKeys = %q, want the readable slug", texts)
	}
}

func TestRankedCandidatesFiltersAndCaps(t *testing.T) {
	scored := []scoredApp{
		{value: manifest.Manifest{ID: "first"}, score: 0.99},
		{value: manifest.Manifest{ID: "second"}, score: 0.95},
		{value: manifest.Manifest{ID: "third"}, score: 0.90},
		{value: manifest.Manifest{ID: "weak"}, score: 0.70},
	}
	candidates := rankedCandidates(scored, 0.82, 2)
	if len(candidates) != 2 || candidates[0].ID != "first" || candidates[1].ID != "second" {
		t.Errorf("rankedCandidates(limit 2) = %#v, want first and second", candidates)
	}
	candidates = rankedCandidates(scored, 0.92, 5)
	if len(candidates) != 2 || candidates[0].ID != "first" || candidates[1].ID != "second" {
		t.Errorf("rankedCandidates(minimum 0.92) = %#v, want first and second", candidates)
	}
}

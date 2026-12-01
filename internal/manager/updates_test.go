package manager

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"omai/internal/config"
	"omai/internal/store"
	"omai/internal/update"
)

type fixtureUpdateProvider struct {
	checkResult   update.CheckResult
	payload       []byte
	checkErr      error
	downloadErr   error
	checkCalls    int
	downloadCalls int
}

func (provider *fixtureUpdateProvider) Check(context.Context, string) (update.CheckResult, error) {
	provider.checkCalls++
	return provider.checkResult, provider.checkErr
}

func (provider *fixtureUpdateProvider) Download(_ context.Context, _, destination string) (update.DownloadResult, error) {
	provider.downloadCalls++
	if provider.downloadErr != nil {
		return update.DownloadResult{}, provider.downloadErr
	}
	if err := os.WriteFile(destination, provider.payload, 0o600); err != nil {
		return update.DownloadResult{}, err
	}
	return update.DownloadResult{
		ControlURL: "https://updates.example/app.zsync",
		TargetURL:  "https://updates.example/app.AppImage",
		Host:       "updates.example",
		Bytes:      int64(len(provider.payload)),
		Integrity:  "test transfer integrity",
	}, nil
}

func TestValidateDownloadedUpdateChecksSizeAndIdentity(t *testing.T) {
	source := makeManagerAppImage(t, "Other App.AppImage", "org.example.Other", "2.0")
	payload, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	stagedPath := filepath.Join(t.TempDir(), "candidate")
	if err := os.WriteFile(stagedPath, payload, 0o700); err != nil {
		t.Fatal(err)
	}
	staged := store.StagedPayload{Path: stagedPath}
	manager, err := New(t.TempDir(), "", config.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	check := update.CheckResult{TargetBytes: int64(len(payload))}

	if _, err := manager.validateDownloadedUpdate(staged, int64(len(payload)), check, "org.example.Other"); err != nil {
		t.Fatalf("validateDownloadedUpdate(matching identity) error = %v", err)
	}
	if _, err := manager.validateDownloadedUpdate(staged, int64(len(payload))-1, check, "org.example.Other"); err == nil {
		t.Error("validateDownloadedUpdate() error = nil, want size mismatch")
	}
	if _, err := manager.validateDownloadedUpdate(staged, int64(len(payload)), check, "org.example.Expected"); err == nil ||
		!strings.Contains(err.Error(), "org.example.Other") {
		t.Errorf("validateDownloadedUpdate() error = %v, want identity mismatch", err)
	}
}

func TestApplyUpdateReplacesValidatedImageAndPreservesIdentity(t *testing.T) {
	source := makeManagerAppImage(t, "Original.AppImage", "org.example.Updated", "1.0")
	replacementPath := makeManagerAppImage(t, "Replacement.AppImage", "org.example.Updated", "2.0")
	replacement, err := os.ReadFile(replacementPath)
	if err != nil {
		t.Fatal(err)
	}
	manager, err := New(t.TempDir(), "", config.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	copySource := true
	installed, err := manager.Install(source, InstallOptions{Copy: &copySource})
	if err != nil {
		t.Fatal(err)
	}
	oldPayload, err := os.ReadFile(installed.PayloadPath)
	if err != nil {
		t.Fatal(err)
	}
	provider := &fixtureUpdateProvider{
		checkResult: update.CheckResult{Status: update.StatusAvailable, TargetBytes: int64(len(replacement))},
		payload:     replacement,
	}
	manager.updates = provider

	result, err := manager.ApplyUpdate(context.Background(), installed.Manifest.ID)
	if err != nil {
		t.Fatalf("ApplyUpdate() error = %v", err)
	}
	if result.Manifest.ID != installed.Manifest.ID ||
		result.Manifest.CommandName != installed.Manifest.CommandName ||
		!result.Manifest.InstalledAt.Equal(installed.Manifest.InstalledAt) {
		t.Errorf("updated manifest changed stable install identity: %#v", result.Manifest)
	}
	if result.Manifest.Version == nil || *result.Manifest.Version != "2.0" {
		t.Errorf("updated version = %v, want 2.0", result.Manifest.Version)
	}
	current, err := os.ReadFile(installed.PayloadPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(current) == string(oldPayload) {
		t.Fatal("ApplyUpdate() left the old payload installed")
	}
	if result.Bytes != int64(len(replacement)) || result.Host != "updates.example" {
		t.Errorf("ApplyUpdate() result = %#v", result)
	}
}

func TestApplyUpdateKeepsOldPayloadWhenDownloadedImageIsInvalid(t *testing.T) {
	source := makeManagerAppImage(t, "Protected.AppImage", "org.example.Protected", "1.0")
	manager, err := New(t.TempDir(), "", config.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	copySource := true
	installed, err := manager.Install(source, InstallOptions{Copy: &copySource})
	if err != nil {
		t.Fatal(err)
	}
	oldPayload, err := os.ReadFile(installed.PayloadPath)
	if err != nil {
		t.Fatal(err)
	}
	manager.updates = &fixtureUpdateProvider{
		checkResult: update.CheckResult{Status: update.StatusAvailable, TargetBytes: 16},
		payload:     []byte("not an AppImage"),
	}
	if _, err := manager.ApplyUpdate(context.Background(), installed.Manifest.ID); err == nil {
		t.Fatal("ApplyUpdate() error = nil, want invalid AppImage rejection")
	}
	current, err := os.ReadFile(installed.PayloadPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(current) != string(oldPayload) {
		t.Fatal("failed update replaced the prior managed payload")
	}
	staging, err := filepath.Glob(filepath.Join(manager.StoreRoot(), ".staging", "*.tmp"))
	if err != nil {
		t.Fatal(err)
	}
	if len(staging) != 0 {
		t.Errorf("failed update left staging files behind: %v", staging)
	}
}

func TestCheckUpdatesReportsEveryRequestedID(t *testing.T) {
	source := makeManagerAppImage(t, "Check All IDs.AppImage", "org.example.CheckAllIDs", "1.0")
	manager, err := New(t.TempDir(), "", config.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	copySource := true
	installed, err := manager.Install(source, InstallOptions{
		Copy: &copySource, CommandName: "check-all-ids",
	})
	if err != nil {
		t.Fatal(err)
	}
	manager.updates = &fixtureUpdateProvider{
		checkResult: update.CheckResult{Status: update.StatusAvailable},
	}
	results, err := manager.CheckUpdates(context.Background(), "missing-app", installed.Manifest.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 2 {
		t.Fatalf("CheckUpdates() returned %d results, want 2", len(results))
	}
	if results[0].ID != "missing-app" || results[0].Result.Status != update.StatusFailed || results[0].Err == nil {
		t.Errorf("missing app result = %#v, want failed status", results[0])
	}
	if results[1].ID != installed.Manifest.ID || results[1].Result.Status != update.StatusAvailable || results[1].Err != nil {
		t.Errorf("installed app result = %#v, want available status", results[1])
	}
}

func TestInstallListAndInfoNeverCallUpdateProvider(t *testing.T) {
	source := makeManagerAppImage(t, "No Background Check.AppImage", "org.example.NoBackgroundCheck", "1.0")
	manager, err := New(t.TempDir(), "", config.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	provider := &fixtureUpdateProvider{
		checkResult: update.CheckResult{Status: update.StatusAvailable},
	}
	manager.updates = provider
	copySource := true
	installed, err := manager.Install(source, InstallOptions{Copy: &copySource})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.List(); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Info(installed.Manifest.ID); err != nil {
		t.Fatal(err)
	}
	if provider.checkCalls != 0 || provider.downloadCalls != 0 {
		t.Errorf("passive operations made update-provider calls: checks=%d downloads=%d",
			provider.checkCalls, provider.downloadCalls)
	}
}

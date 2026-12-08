package profile

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func setupHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	return home
}

func TestReplaceSymlinkAtomic(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a")
	b := filepath.Join(dir, "b")
	link := filepath.Join(dir, "Claude")
	for _, d := range []string{a, b} {
		if err := os.Mkdir(d, 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(a, link); err != nil {
		t.Fatal(err)
	}
	if err := ReplaceSymlinkAtomic(b, link); err != nil {
		t.Fatalf("ReplaceSymlinkAtomic: %v", err)
	}
	if got, _ := os.Readlink(link); got != b {
		t.Fatalf("link points at %q, want %q", got, b)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 3 {
		t.Fatalf("expected no leftover temp links, got %d entries", len(entries))
	}
}

func readJSON(t *testing.T, path string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	m := map[string]any{}
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestEnsureFilesystemExtensionConfigPreservesFields(t *testing.T) {
	home := setupHome(t)
	profilePath := t.TempDir()
	settingsDir := filepath.Join(profilePath, "Claude Extensions Settings")
	if err := os.MkdirAll(settingsDir, 0755); err != nil {
		t.Fatal(err)
	}
	cfgFile := filepath.Join(settingsDir, "ant.dir.ant.anthropic.filesystem.json")
	orig := `{"isEnabled":false,"version":"2","userConfig":{"allowed_directories":["/x"],"other":7}}`
	if err := os.WriteFile(cfgFile, []byte(orig), 0600); err != nil {
		t.Fatal(err)
	}

	if err := EnsureFilesystemExtensionConfig(profilePath); err != nil {
		t.Fatal(err)
	}
	m := readJSON(t, cfgFile)
	if m["isEnabled"] != false {
		t.Errorf("isEnabled changed: %v", m["isEnabled"])
	}
	if m["version"] != "2" {
		t.Errorf("top-level field lost: %v", m)
	}
	uc := m["userConfig"].(map[string]any)
	if uc["other"] != float64(7) {
		t.Errorf("userConfig field lost: %v", uc)
	}
	dirs := uc["allowed_directories"].([]any)
	want := filepath.Join(home, ".claude-switch")
	if len(dirs) != 2 || dirs[0] != "/x" || dirs[1] != want {
		t.Errorf("allowed_directories = %v", dirs)
	}
	if fi, _ := os.Stat(cfgFile); fi.Mode().Perm() != 0600 {
		t.Errorf("file mode changed to %v", fi.Mode().Perm())
	}

	// Second call is a no-op.
	before, _ := os.ReadFile(cfgFile)
	if err := EnsureFilesystemExtensionConfig(profilePath); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(cfgFile)
	if string(before) != string(after) {
		t.Error("second call rewrote the file")
	}
}

func TestEnsureFilesystemExtensionConfigKeepsInvalidFile(t *testing.T) {
	setupHome(t)
	profilePath := t.TempDir()
	settingsDir := filepath.Join(profilePath, "Claude Extensions Settings")
	_ = os.MkdirAll(settingsDir, 0755)
	cfgFile := filepath.Join(settingsDir, "ant.dir.ant.anthropic.filesystem.json")
	_ = os.WriteFile(cfgFile, []byte("{not json"), 0644)

	if err := EnsureFilesystemExtensionConfig(profilePath); err == nil {
		t.Fatal("expected error for invalid JSON")
	}
	if data, _ := os.ReadFile(cfgFile); string(data) != "{not json" {
		t.Fatal("invalid file was overwritten")
	}
}

func TestEnsureFilesystemExtensionConfigCreatesMissing(t *testing.T) {
	setupHome(t)
	profilePath := t.TempDir()
	if err := EnsureFilesystemExtensionConfig(profilePath); err != nil {
		t.Fatal(err)
	}
	m := readJSON(t, filepath.Join(profilePath, "Claude Extensions Settings", "ant.dir.ant.anthropic.filesystem.json"))
	if m["isEnabled"] != true {
		t.Errorf("new config should be enabled: %v", m)
	}
}

func TestRecoveryActionFor(t *testing.T) {
	cases := []struct {
		step   SwitchJournalStep
		active string
		want   RecoveryAction
	}{
		{StepStarted, "src", RecoverDiscard},
		{StepClaudeStopped, "src", RecoverCompleteSwitch},
		{StepHandoffDone, "src", RecoverCompleteSwitch},
		{StepSymlinkUpdated, "src", RecoverCompleteSwitch},
		{StepSymlinkUpdated, "dst", RecoverLaunchOnly},
		{StepStarted, "dst", RecoverLaunchOnly},
	}
	for _, c := range cases {
		j := &SwitchJournal{Source: "src", Target: "dst", Step: c.step}
		if got := RecoveryActionFor(j, c.active); got != c.want {
			t.Errorf("step %s active %s: got %v want %v", c.step, c.active, got, c.want)
		}
	}
}

func writeAccountBlob(t *testing.T, profilePath, email string) {
	t.Helper()
	blobDir := filepath.Join(profilePath, "IndexedDB", "https_claude.ai_0.indexeddb.blob", "1")
	if err := os.MkdirAll(blobDir, 0755); err != nil {
		t.Fatal(err)
	}
	data := append([]byte("email_address\""), byte(len(email)))
	data = append(data, []byte(email)...)
	if err := os.WriteFile(filepath.Join(blobDir, "1"), data, 0644); err != nil {
		t.Fatal(err)
	}
}

// Renames an inactive profile only, so the test never touches a running Claude.
func TestRenameProfilesByEmailInactive(t *testing.T) {
	home := setupHome(t)
	profiles := filepath.Join(home, ".claude-switch", "profiles")
	active := filepath.Join(profiles, "active")
	old := filepath.Join(profiles, "work")
	for _, d := range []string{active, old} {
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatal(err)
		}
	}
	writeAccountBlob(t, old, "dev@example.com")
	dataLink := filepath.Join(home, "Claude")
	if err := os.Symlink(active, dataLink); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_DATA_DIR", dataLink)

	if err := RenameProfilesByEmail(false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(profiles, "dev@example.com")); err != nil {
		t.Fatalf("profile not renamed: %v", err)
	}
	if got, _ := os.Readlink(dataLink); got != active {
		t.Fatalf("active symlink changed to %q", got)
	}
}

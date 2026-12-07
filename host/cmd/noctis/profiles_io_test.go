package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProfilesExportToStdout(t *testing.T) {
	sandbox(t)
	exec(t, "profiles", "create", "Work")
	out, _, code := exec(t, "profiles", "export", "--out", "-", "Work")
	if code != exitOK {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(out, "noctis-routing-profile") || !strings.Contains(out, "\"Work\"") {
		t.Errorf("export: %s", out)
	}
}

func TestProfilesExportImportRoundTripCLI(t *testing.T) {
	sandbox(t)
	exec(t, "profiles", "create", "Work")
	exec(t, "profiles", "edit", "--add-proxy", "geosite:google", "Work")
	dir := t.TempDir()
	path := filepath.Join(dir, "p.json")
	if _, _, code := exec(t, "profiles", "export", "--out", path, "Work"); code != exitOK {
		t.Fatalf("export exit %d", code)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("no file: %v", err)
	}
	// Re-export without force is refused.
	if _, _, code := exec(t, "profiles", "export", "--out", path, "Work"); code == exitOK {
		t.Errorf("overwrite was allowed")
	}
	// Force overwrites.
	if _, _, code := exec(t, "profiles", "export", "--force", "--out", path, "Work"); code != exitOK {
		t.Errorf("force refused")
	}
	// Import it (already here -> preview-like unchanged, but applied path runs).
	if _, _, code := exec(t, "profiles", "import", path); code != exitOK {
		t.Errorf("import exit %d", code)
	}
}

func TestProfilesExportDefaultName(t *testing.T) {
	home := sandbox(t)
	exec(t, "profiles", "create", "Work")
	// Run from a working directory we can inspect.
	wd, _ := os.Getwd()
	defer os.Chdir(wd)
	os.Chdir(home)
	if _, _, code := exec(t, "profiles", "export", "Work"); code != exitOK {
		t.Fatalf("export exit %d", code)
	}
	matches, _ := filepath.Glob(filepath.Join(home, "noctis-profile-work-*.json"))
	if len(matches) != 1 {
		t.Errorf("default-named file not written: %v", matches)
	}
}

func TestProfilesImportPreviewAndErrors(t *testing.T) {
	sandbox(t)
	exec(t, "profiles", "create", "Work")
	dir := t.TempDir()
	path := filepath.Join(dir, "p.json")
	exec(t, "profiles", "export", "--out", path, "Work")
	// Preview writes nothing new.
	out, _, code := exec(t, "profiles", "import", "--preview", path)
	if code != exitOK || !strings.Contains(out, "preview") {
		t.Errorf("preview: exit %d, %s", code, out)
	}
	// A backup file is the wrong input.
	bpath := filepath.Join(dir, "b.json")
	if err := os.WriteFile(bpath, []byte(`{"kind":"noctis-backup","format":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, code := exec(t, "profiles", "import", bpath); code != exitUsage {
		t.Errorf("backup-as-profile: exit %d, want %d", code, exitUsage)
	}
}

func TestProfilesIOUsageErrors(t *testing.T) {
	sandbox(t)
	cases := [][]string{
		{"profiles", "export"},
		{"profiles", "import"},
		{"profiles", "export", "--nope", "x"},
		{"profiles", "import", "--nope", "x"},
	}
	for _, args := range cases {
		if _, _, code := exec(t, args...); code != exitUsage {
			t.Errorf("%v: exit %d, want %d", args, code, exitUsage)
		}
	}
	// A missing profile on export keeps exit 1.
	if _, _, code := exec(t, "profiles", "export", "--out", "-", "ghost"); code != exitError {
		t.Errorf("missing export: exit %d", code)
	}
	// A missing file on import is a read error (exit 1).
	if _, _, code := exec(t, "profiles", "import", "/no/such/file.json"); code != exitError {
		t.Errorf("missing file: exit %d", code)
	}
}

func TestProfilesExportWriteError(t *testing.T) {
	sandbox(t)
	exec(t, "profiles", "create", "Work")
	var errw strings.Builder
	// stdout gone during a stdout export.
	if code := run([]string{"profiles", "export", "--out", "-", "Work"}, failWriter{}, &errw); code != exitError {
		t.Errorf("stdout export: exit %d", code)
	}
	// json path-report to a dead stdout.
	dir := t.TempDir()
	if code := run([]string{"profiles", "export", "--json", "--out", filepath.Join(dir, "x.json"), "Work"}, failWriter{}, &errw); code != exitError {
		t.Errorf("json export: exit %d", code)
	}
}

func TestProfilesImportJSONAndBadFile(t *testing.T) {
	sandbox(t)
	exec(t, "profiles", "create", "Work")
	dir := t.TempDir()
	path := filepath.Join(dir, "p.json")
	exec(t, "profiles", "export", "--out", path, "Work")
	// json import output.
	out, _, code := exec(t, "profiles", "import", "--json", path)
	if code != exitOK || !strings.Contains(out, "\"kind\"") {
		t.Errorf("json import: exit %d, %s", code, out)
	}
	// A file that is not valid noctis JSON is a parse error (exit 1), not usage.
	bad := filepath.Join(dir, "junk.json")
	if err := os.WriteFile(bad, []byte("not json at all"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, code := exec(t, "profiles", "import", bad); code != exitError {
		t.Errorf("junk file: exit %d, want %d", code, exitError)
	}
}

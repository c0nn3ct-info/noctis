package main

import (
	"encoding/json"
	"strings"
	"testing"

	"noctis/internal/app"
)

func TestReportText(t *testing.T) {
	sandbox(t)
	exec(t, "add", "ss://aes-256-gcm:pw@1.2.3.4:8388#NYC")
	exec(t, "profiles", "create", "Work")
	out, _, code := exec(t, "report")
	if code != exitOK {
		t.Fatalf("exit %d", code)
	}
	for _, want := range []string{"noctis", "schemas:", "cores:", "policy:", "library:", "1 servers", "sessions: none"} {
		if !strings.Contains(out, want) {
			t.Errorf("report is missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "[report.") || strings.Contains(out, "[cmd.") {
		t.Errorf("unresolved catalog key:\n%s", out)
	}
	// The share link's endpoint must not appear.
	if strings.Contains(out, "1.2.3.4") {
		t.Errorf("report leaked an endpoint:\n%s", out)
	}
}

func TestReportJSON(t *testing.T) {
	sandbox(t)
	out, _, code := exec(t, "report", "--json")
	if code != exitOK {
		t.Fatalf("exit %d", code)
	}
	var rep map[string]any
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatalf("bad json %q: %v", out, err)
	}
	if rep["version"] == nil || rep["schemas"] == nil {
		t.Errorf("json = %v", rep)
	}
}

func TestReportUsageAndWriteErrors(t *testing.T) {
	sandbox(t)
	if _, _, code := exec(t, "report", "extra"); code != exitUsage {
		t.Errorf("extra arg: exit %d", code)
	}
	if _, _, code := exec(t, "report", "--nope"); code != exitUsage {
		t.Errorf("bad flag: exit %d", code)
	}
	var errw strings.Builder
	if code := run([]string{"report"}, failWriter{}, &errw); code != exitError {
		t.Errorf("text write: exit %d", code)
	}
	if code := run([]string{"report", "--json"}, failWriter{}, &errw); code != exitError {
		t.Errorf("json write: exit %d", code)
	}
}

func TestReportOpenFailure(t *testing.T) {
	t.Setenv("HOME", "")
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("XDG_RUNTIME_DIR", "")
	t.Setenv("LOCALAPPDATA", "")
	t.Setenv("USERPROFILE", "")
	if _, _, code := exec(t, "report"); code != exitError {
		t.Errorf("open failure: exit %d", code)
	}
}

func TestRenderReportFull(t *testing.T) {
	rep := &app.Report{
		Version:  "1.2.3",
		Platform: "darwin-arm64",
		Schemas:  app.ReportSchemas{Store: 1, Backup: 1, Journal: 1, Registry: 1},
		Cores: []app.ReportCore{
			{ID: "sing-box", Available: true, Version: "1.12.0"},
			{ID: "xray", Available: false, Error: "not found"},
		},
		Preferred:   "auto",
		SystemProxy: app.ReportProxy{Supported: true, Backend: "networksetup", Scope: "services"},
		Policy:      app.ReportPolicy{DefaultMode: 2, Mode: "rules", ActiveProfile: true, BindInterface: "auto", FetchRoute: "direct"},
		Identity:    app.ReportIdentity{Present: true, Source: "generated"},
		Counts:      app.ReportCounts{Servers: 3, Unsupported: 1, Subscriptions: 2, Profiles: 1},
		Sessions: []app.ReportSession{
			{SessionID: "abcdef1234", Surface: "system", Core: "sing-box", Mode: 2, Lifecycle: "active"},
			{SessionID: "99887766aa", Surface: "run", Core: "xray", Mode: 1, Lifecycle: "stopping", Stale: true},
		},
		SessionProblems: 1,
	}
	e := &env{cat: catalogForTest()}
	out := renderReport(e, rep)
	for _, want := range []string{
		"1.2.3", "sing-box 1.12.0", "not found", "networksetup",
		"active profile", "generated (present)", "3 servers", "sessions: 2",
		"active", "owner gone", "registry record would not read",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("full render missing %q:\n%s", want, out)
		}
	}
}

func TestRenderReportUnsupportedProxyAndAbsentIdentity(t *testing.T) {
	rep := &app.Report{
		Version: "1", Platform: "linux-amd64",
		SystemProxy: app.ReportProxy{Supported: false, Reason: "unsupported OS"},
		Policy:      app.ReportPolicy{Mode: "global", BindInterface: "auto", FetchRoute: "auto"},
		Identity:    app.ReportIdentity{Present: false, Source: "none"},
	}
	e := &env{cat: catalogForTest()}
	out := renderReport(e, rep)
	if !strings.Contains(out, "unavailable: unsupported OS") || !strings.Contains(out, "none yet") || !strings.Contains(out, "none found") {
		t.Errorf("render:\n%s", out)
	}
}

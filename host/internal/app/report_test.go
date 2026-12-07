package app

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"noctis/internal/domain"
	"noctis/internal/store"
)

func TestReportGathersRedacted(t *testing.T) {
	a := testApp(t)
	a.SystemProxy = newFakeProxy()
	if _, err := a.AddServers([]string{linkNL, linkDE}); err != nil {
		t.Fatal(err)
	}
	a.CreateProfile("Work")
	a.GenerateIdentity()

	rep, err := a.Report(context.Background())
	if err != nil {
		t.Fatalf("report: %v", err)
	}
	if rep.Version != Version {
		t.Errorf("version = %q", rep.Version)
	}
	if !strings.Contains(rep.Platform, "-") {
		t.Errorf("platform = %q", rep.Platform)
	}
	if rep.Schemas.Store != store.SchemaVersion || rep.Schemas.Journal == 0 {
		t.Errorf("schemas = %+v", rep.Schemas)
	}
	if rep.Counts.Servers != 2 || rep.Counts.Profiles != 1 {
		t.Errorf("counts = %+v", rep.Counts)
	}
	if !rep.Identity.Present || rep.Identity.Source != "generated" {
		t.Errorf("identity = %+v", rep.Identity)
	}
	if !rep.SystemProxy.Supported || rep.SystemProxy.Backend != "fake" {
		t.Errorf("system proxy = %+v", rep.SystemProxy)
	}
	if rep.Policy.Mode == "" {
		t.Errorf("policy = %+v", rep.Policy)
	}

	// The bundle must carry no secret: not the device id, not a share link, not
	// a credential. Check the marshalled form against the real values.
	data, _ := json.Marshal(rep)
	blob := string(data)
	id, _ := a.Identity()
	for _, secret := range []string{id.ClientHWID, "vless://", "trojan://", "nl.example", "hunter2"} {
		if secret != "" && strings.Contains(blob, secret) {
			t.Errorf("report leaked %q:\n%s", secret, blob)
		}
	}
}

func TestReportUnsupportedProxy(t *testing.T) {
	a := testApp(t)
	fp := newFakeProxy()
	fp.supported = false
	fp.reason = "not here"
	a.SystemProxy = fp
	rep, err := a.Report(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if rep.SystemProxy.Supported || rep.SystemProxy.Reason != "not here" {
		t.Errorf("proxy = %+v", rep.SystemProxy)
	}
}

func TestReportCountsUnsupportedServers(t *testing.T) {
	a := testApp(t)
	a.SystemProxy = newFakeProxy()
	_, err := a.Store.Update(0, func(st *store.State) error {
		st.Servers = append(st.Servers, &domain.Server{ID: "u-000000", Name: "Bad", Unsupported: []string{"no core"}})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	rep, err := a.Report(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if rep.Counts.Servers != 1 || rep.Counts.Unsupported != 1 {
		t.Errorf("counts = %+v", rep.Counts)
	}
}

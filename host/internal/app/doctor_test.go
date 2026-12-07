package app

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"noctis/internal/core"
	"noctis/internal/domain"
)

// coresEnv describes a machine with the given cores on PATH, each printing the
// given version banner.
func coresEnv(banners map[string]string) core.Env {
	return core.Env{
		GOOS:       "linux",
		Getenv:     func(string) string { return "" },
		Executable: func() (string, error) { return "", errors.New("none") },
		LookPath: func(name string) (string, error) {
			if _, ok := banners[name]; ok {
				return "/bin/" + name, nil
			}
			return "", errors.New("not found")
		},
		Stat: os.Stat,
		Run: func(_ context.Context, path string, _ ...string) ([]byte, error) {
			return []byte(banners[strings.TrimPrefix(path, "/bin/")]), nil
		},
	}
}

func TestDoctor(t *testing.T) {
	a := testApp(t)
	a.Cores = coresEnv(map[string]string{"sing-box": "sing-box version 1.13.21", "xray": "no banner"})
	d, err := a.Doctor(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if d.Version == "" || !strings.Contains(d.Platform, "-") || d.Preferred != "auto" || len(d.Roots) != 3 {
		t.Errorf("doctor = %+v", d)
	}
	if len(d.Cores) != 3 || !d.Cores[0].Available || d.Cores[0].Version != "1.13.21" || !d.Cores[1].Available || d.Cores[1].Version != "" || d.Cores[2].Available {
		t.Errorf("cores = %+v", d.Cores)
	}
	installed := a.InstalledCores(context.Background())
	if len(installed) != 2 || installed[0] != domain.CoreSingBox || installed[1] != domain.CoreXray {
		t.Errorf("installed = %v", installed)
	}
	if err := os.WriteFile(a.Store.Path(), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Doctor(context.Background()); err == nil {
		t.Error("doctor on a corrupt store succeeded")
	}
}

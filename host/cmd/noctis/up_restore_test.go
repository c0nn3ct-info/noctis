package main

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"testing"

	"noctis/internal/app"
	"noctis/internal/i18n"
	"noctis/internal/service"
)

// stopMode3 runs a real mode-0 session through follow with System set to 3 and
// ends it by cancelling the context: the release outcome comes from the stubbed
// seam, because a real capture needs the privileged component.
func stopMode3(t *testing.T, json bool, done bool, rerr error) (out, errw string, err error) {
	t.Helper()
	sandbox(t)
	installFakeCores(t, "sing-box")
	exec(t, "add", trojanLink)
	old := tunReleased
	t.Cleanup(func() { tunReleased = old })
	tunReleased = func(*app.App) (bool, error) { return done, rerr }

	var o, w strings.Builder
	e := &env{out: &o, errw: &w, cat: i18n.Default, json: json}
	a, err := app.Open(app.Options{Env: osEnv(), Cat: i18n.Default})
	if err != nil {
		t.Fatal(err)
	}
	r, err := a.Up(context.Background(), app.UpInput{Ref: "Frankfurt"})
	if err != nil {
		t.Fatal(err)
	}
	r.System = 3
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err = e.follow(ctx, a, r)
	return o.String(), w.String(), err
}

func TestUpSaysTheNetworkMayStillBeBlocked(t *testing.T) {
	_, errw, _ := stopMode3(t, false, true, errors.New("read unix ->/run/noctis/broker.sock: i/o timeout"))
	for _, want := range []string{"The network may still be blocked", "i/o timeout", service.UnblockCommandFor(runtime.GOOS)} {
		if !strings.Contains(errw, want) {
			t.Errorf("stderr lacks %q:\n%s", want, errw)
		}
	}
	if blocked, stopped := strings.Index(errw, "may still be blocked"), strings.Index(errw, "stopped."); blocked < 0 || stopped < blocked {
		t.Errorf("the warning must come before stopped.:\n%s", errw)
	}
}

func TestUpSaysNothingMoreWhenTheNetworkCameBack(t *testing.T) {
	_, errw, _ := stopMode3(t, false, true, nil)
	if !strings.Contains(errw, "stopped.") || strings.Contains(errw, "may still be blocked") {
		t.Errorf("stderr:\n%s", errw)
	}
}

func TestUpJSONStoppedCarriesTheRestoreError(t *testing.T) {
	out, _, _ := stopMode3(t, true, true, errors.New("i/o timeout"))
	if !strings.Contains(out, `"event":"stopped"`) && !strings.Contains(out, `"event": "stopped"`) || !strings.Contains(out, `"tunRestoreError"`) || !strings.Contains(out, "i/o timeout") {
		t.Errorf("stdout:\n%s", out)
	}
}

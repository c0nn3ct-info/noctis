package systemproxy

import (
	"errors"
	"reflect"
	"testing"
)

type fakeWininet struct {
	settings          map[string]wininetRaw
	entries           []string
	enumErr, queryErr error
	calls             []string
}

func (f *fakeWininet) query(conn string) (wininetRaw, error) {
	f.calls = append(f.calls, "read "+conn)
	if f.queryErr != nil {
		return wininetRaw{}, f.queryErr
	}
	raw, ok := f.settings[conn]
	if !ok {
		return raw, errors.New("unknown connection")
	}
	return raw, nil
}

func (f *fakeWininet) set(conn string, raw wininetRaw) error {
	f.calls = append(f.calls, "set "+conn)
	f.settings[conn] = raw
	return nil
}

func (f *fakeWininet) notify() error                  { f.calls = append(f.calls, "notify"); return nil }
func (f *fakeWininet) connections() ([]string, error) { return f.entries, f.enumErr }

func TestWininetServer(t *testing.T) {
	http := Proxy{"localhost", 8000, true}
	https := Proxy{"::1", 443, true}
	socks := Proxy{"::1", 1080, true}
	for _, tc := range []struct {
		server             string
		flags              uint32
		web, secure, socks Proxy
	}{
		{"localhost:8000", winProxy, http, http, Proxy{}},
		{"[::1]:443", winProxy, https, https, Proxy{}},
		{"HTTP=localhost:8000;https=[::1]:443;socks=[::1]:1080;ftp=other:2", winProxy, http, https, socks},
		{"http=localhost:8000", winDirect, Proxy{"localhost", 8000, false}, Proxy{}, Proxy{}},
		{"http=:123;https=n:0;socks=oops;ftp=q:1;http=h:65536", winProxy, Proxy{}, Proxy{}, Proxy{}},
	} {
		t.Run(tc.server, func(t *testing.T) {
			w := windowsBackend{&fakeWininet{settings: map[string]wininetRaw{"": {Flags: tc.flags, Server: tc.server}}}}
			s, err := w.ReadService(t.Context(), "LAN")
			if err != nil || s.Web != tc.web || s.SecureWeb != tc.secure || s.SOCKS != tc.socks {
				t.Fatalf("read %+v, %v", s, err)
			}
		})
	}
}

func TestWininetConnectionsAndRestore(t *testing.T) {
	ctx := t.Context()
	original := []wininetRaw{
		{Flags: winAutoURL | winAutoDetect, Server: "ftp=legacy:900;SOCKS=old:3", Bypass: " Corp ; ;<LOCAL>;corp ", URL: "http://example.test/lan.pac"},
		{Flags: winDirect | winProxy | 0x100, Server: "vpn:81", Bypass: " VPN ;", URL: "http://example.test/dormant.pac"},
	}
	api := &fakeWininet{entries: []string{"LAN", "LAN"}, settings: map[string]wininetRaw{"": original[0], "LAN": original[1]}}
	w := windowsBackend{api}
	base, err := w.ReadBaseline(ctx)
	if err != nil || len(base.Services) != 2 {
		t.Fatalf("baseline %+v, %v", base, err)
	}
	if s := base.Services[0]; !s.PACEnabled || !s.AutoDiscovery || !reflect.DeepEqual(s.Bypass, []string{"Corp", "<LOCAL>", "corp"}) {
		t.Fatalf("LAN %+v", s)
	}
	want := w.Desired(base, Intent{"::1", 8080, []string{"LOCALHOST", " corp ", "Extra"}})
	if len(want) != 2 {
		t.Fatalf("desired services %+v", want)
	}
	for i, conn := range []string{"", "LAN"} {
		name := []string{"LAN", "RAS: LAN"}[i]
		bypass := [][]string{{"Corp", "<LOCAL>", "localhost", "127.*", "[::1]", "Extra"}, {"VPN", "<local>", "localhost", "127.*", "[::1]", "corp", "Extra"}}[i]
		proxy := Proxy{"::1", 8080, true}
		expected := Service{Name: name, ID: conn, Web: proxy, SecureWeb: proxy, Bypass: bypass}
		if !reflect.DeepEqual(want[i], expected) {
			t.Fatalf("desired %+v, want %+v", want[i], expected)
		}
		api.calls = nil
		applied, err := w.ApplyService(ctx, want[i])
		writeCalls := []string{"set " + conn, "notify", "read " + conn}
		if err != nil || !reflect.DeepEqual(api.calls, writeCalls) {
			t.Fatalf("apply %q: %v, %v", conn, api.calls, err)
		}
		native := api.settings[conn]
		if native.Flags != winDirect|winProxy || native.Server != "http=[::1]:8080;https=[::1]:8080" || native.URL != "" || applied.Native == "" {
			t.Fatalf("applied %+v", native)
		}
		applied.Native = ""
		if !reflect.DeepEqual(applied, expected) {
			t.Fatalf("apply returned %+v", applied)
		}
		api.calls = nil
		restored, err := w.RestoreService(ctx, base.Services[i])
		if err != nil || !reflect.DeepEqual(api.calls, writeCalls) || !reflect.DeepEqual(restored, base.Services[i]) || api.settings[conn] != original[i] {
			t.Fatalf("restore %q: %+v, %v, %v", conn, restored, api.calls, err)
		}
		got, err := w.ReadService(ctx, name)
		if err != nil || got.Native != base.Services[i].Native {
			t.Fatalf("journal read %q: %+v, %v", name, got, err)
		}
	}
}

func TestWininetCapabilitiesAndEnumerationFailure(t *testing.T) {
	ctx := t.Context()
	api := &fakeWininet{settings: map[string]wininetRaw{"": {}}, enumErr: errors.New("RAS unavailable")}
	w := windowsBackend{api}
	if c := w.Capabilities(ctx); !c.Supported || c.Backend != "wininet" || !c.PerUser || c.Scope != "this Windows user (Internet Options)" {
		t.Fatal(c)
	}
	if b, err := w.ReadBaseline(ctx); err != nil || len(b.Services) != 1 || b.Services[0].Name != "LAN" {
		t.Fatalf("baseline %+v, %v", b, err)
	}
	api.queryErr = errors.New("cannot query LAN")
	if c := w.Capabilities(ctx); c.Supported || c.Reason == "" {
		t.Fatal(c)
	}
	if _, err := w.ReadBaseline(ctx); !errors.Is(err, api.enumErr) || !errors.Is(err, api.queryErr) {
		t.Fatal(err)
	}
}

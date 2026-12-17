package app

import (
	"reflect"
	"testing"

	"noctis/internal/domain"
)

func TestDescribeTransport(t *testing.T) {
	cases := []struct {
		name string
		in   *domain.Transport
		want string
	}{
		{"absent", nil, ""},
		{"tcp", &domain.Transport{Kind: domain.TransportTCP}, "tcp"},
		{"tcp with a header", &domain.Transport{Kind: domain.TransportTCP, HeaderType: "http"}, "tcp header=http"},
		{"ws", &domain.Transport{Kind: domain.TransportWS, Path: "/w", Host: []string{"cdn"}}, "ws /w host=cdn"},
		{"grpc", &domain.Transport{Kind: domain.TransportGRPC, ServiceName: "s", Mode: "gun"}, "grpc s mode=gun"},
		{"bare grpc", &domain.Transport{Kind: domain.TransportGRPC}, "grpc"},
		{"h2 with several hosts", &domain.Transport{Kind: domain.TransportHTTP, Host: []string{"a", "b"}}, "http host=a,b"},
		{
			"xhttp counts its extra keys rather than dumping them",
			&domain.Transport{Kind: domain.TransportXHTTP, Mode: "packet-up", Extra: map[string]any{"xmux": 1}},
			"xhttp mode=packet-up +1 extra",
		},
		{"kcp says its header and keeps the seed to itself", &domain.Transport{Kind: domain.TransportKCP, Seed: "s3cret", HeaderType: "wechat-video"}, "kcp header=wechat-video"},
		{"bare kcp", &domain.Transport{Kind: domain.TransportKCP}, "kcp"},
		{
			"an unimplemented transport says so",
			&domain.Transport{Kind: domain.TransportUnsupported, Type: "kcp"},
			"kcp (no core implements this)",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := DescribeTransport(tc.in); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestDescribeSecurity(t *testing.T) {
	cases := []struct {
		name string
		in   *domain.Security
		want string
	}{
		{"absent", nil, ""},
		{"none reads as nothing", &domain.Security{Kind: domain.SecurityNone}, ""},
		{"tls", &domain.Security{Kind: domain.SecurityTLS, ServerName: "s", ALPN: []string{"h2"}, Fingerprint: "chrome"}, "tls sni=s alpn=h2 fp=chrome"},
		// Worth its own word: it turns off the check that makes TLS mean
		// anything.
		{"insecure is spelled out", &domain.Security{Kind: domain.SecurityTLS, AllowInsecure: true}, "tls insecure"},
		{"reality", &domain.Security{Kind: domain.SecurityReality, ServerName: "s"}, "reality sni=s"},
		{"unsupported", &domain.Security{Kind: domain.SecurityUnsupported, Type: "xtls"}, "xtls (not supported)"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := DescribeSecurity(tc.in); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestSummarize(t *testing.T) {
	a := &App{}
	s, err := a.ParseURI("ss://aes-256-gcm:hunter2@1.2.3.4:8388#SS")
	if err != nil {
		t.Fatal(err)
	}

	public := Summarize(s, false)
	if public.Raw != "" || public.Credentials != nil {
		t.Errorf("secrets in the default view: %+v", public)
	}
	if public.Name != "SS" || public.Port != 8388 || public.Fingerprint == "" {
		t.Errorf("got %+v", public)
	}
	if !reflect.DeepEqual(public.Cores, []string{"sing-box", "xray", "mihomo"}) {
		t.Errorf("cores = %v", public.Cores)
	}

	withSecrets := Summarize(s, true)
	if withSecrets.Credentials["password"] != "hunter2" || withSecrets.Raw == "" {
		t.Errorf("--include-secrets withheld them: %+v", withSecrets)
	}
}

func TestSummarizeFlagsUnrunnableAndPlaceholders(t *testing.T) {
	a := &App{}
	s, err := a.ParseURI("vless://u@h.example:443?type=meek")
	if err != nil {
		t.Fatal(err)
	}
	got := Summarize(s, false)
	if len(got.Cores) != 0 || len(got.Unsupported) == 0 {
		t.Errorf("got %+v", got)
	}

	sentinel, err := a.ParseURI("trojan://x@0.0.0.0:1#Limit of devices reached")
	if err != nil {
		t.Fatal(err)
	}
	if got := Summarize(sentinel, false); got.Sentinel != string(domain.SentinelHWID) {
		t.Errorf("sentinel = %q", got.Sentinel)
	}
}

func TestParseURIPropagatesFailure(t *testing.T) {
	if _, err := (&App{}).ParseURI("nope://"); err == nil {
		t.Fatal("want a failure")
	}
}

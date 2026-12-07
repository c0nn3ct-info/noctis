package domain

import (
	"encoding/json"
	"testing"
)

func TestRoutingEmptyAndOrder(t *testing.T) {
	if !NewRouting().IsEmpty() || !(*Routing)(nil).IsEmpty() {
		t.Error("a fresh routing is empty")
	}
	r := NewRouting()
	r.ProxyGeosite = []string{"google"}
	if r.IsEmpty() {
		t.Error("a geosite entry makes it non-empty")
	}
	m := NewRouting()
	m.Mode = RoutingGlobal
	if m.IsEmpty() {
		t.Error("a mode makes it non-empty")
	}
	if ParseRuleOrder(" Direct-Block-Proxy ") != "direct-block-proxy" || ParseRuleOrder("nope") != "" {
		t.Error("ParseRuleOrder is wrong")
	}
	// The three domain buckets always encode, even empty.
	data, _ := json.Marshal(NewRouting())
	if string(data) != `{"proxyDomains":[],"directDomains":[],"blockDomains":[]}` {
		t.Errorf("encoded = %s", data)
	}
}

// A nil transport is the same tunnel as an explicit plain-TCP one, and a nil
// security the same as an explicit none, whichever parser built the server.
func TestFingerprintNormalisesAbsentLayers(t *testing.T) {
	a := &Server{Protocol: Shadowsocks, Host: "h", Port: 1, Method: "m", Password: "p"}
	b := &Server{Protocol: Shadowsocks, Host: "h", Port: 1, Method: "m", Password: "p",
		Transport: &Transport{Kind: TransportTCP}, Security: &Security{Kind: SecurityNone}}
	if FingerprintOf(a) != FingerprintOf(b) {
		t.Error("absent and explicit-default layers hash differently")
	}
	// And the same server out of a URI and out of a sing-box document agree.
	uri, err := ParseURI("trojan://pw@de.example:443?sni=de.example#Frankfurt")
	if err != nil {
		t.Fatal(err)
	}
	doc := ParsePayload(`{"outbounds":[{"type":"trojan","tag":"x","server":"de.example","server_port":443,"password":"pw","tls":{"enabled":true,"server_name":"de.example"}}]}`)
	if len(doc.Servers) != 1 || doc.Servers[0].Fingerprint != uri.Fingerprint {
		t.Errorf("URI and sing-box fingerprints differ for the same tunnel")
	}
}

func TestAnyValueReaders(t *testing.T) {
	if _, ok := asNum(float32(1.5)); !ok {
		t.Error("float32")
	}
	if _, ok := asNum(int64(3)); !ok {
		t.Error("int64")
	}
	if _, ok := asNum(uint64(3)); !ok {
		t.Error("uint64")
	}
	if _, ok := asNum(json.Number("4")); !ok {
		t.Error("json.Number")
	}
	if _, ok := asNum(json.Number("x")); ok {
		t.Error("bad json.Number accepted")
	}
	if _, ok := asNum("7"); ok {
		t.Error("a string is not a number")
	}
	if n, ok := asInt(1.5, false); ok || n != 0 {
		t.Error("a fraction is not an int")
	}
	if _, ok := asInt(1e12, false); ok {
		t.Error("out of range accepted")
	}
	if n, ok := asInt("12", true); !ok || n != 12 {
		t.Error("loose digits")
	}
	if _, ok := asInt("12", false); ok {
		t.Error("strict digits accepted")
	}
	if asPort(70000, false) != 0 || asPort(0, false) != 0 || asPort(443, false) != 443 {
		t.Error("asPort range")
	}
	if asStrList("x") != nil || len(asStrList([]any{"a", 1, "b"})) != 2 {
		t.Error("asStrList")
	}
	if asIntList("x") != nil || len(asIntList([]any{1, "a", 2.0})) != 2 {
		t.Error("asIntList")
	}
	if !truthy(true) || !truthy("TRUE") || truthy("no") || truthy(1) {
		t.Error("truthy")
	}
	if compactJSON(make(chan int)) != "" {
		t.Error("unencodable value should give empty raw")
	}
	if nonEmpty("", " ", "x") != "x" || nonEmpty() != "" {
		t.Error("nonEmpty")
	}
}

// Identify keeps an id it is given and mints one otherwise; the derived fields
// are recomputed either way.
func TestIdentify(t *testing.T) {
	s := &Server{ID: "keep-me", Protocol: Trojan, Host: "h", Port: 1, Password: "p", Transport: &Transport{Kind: TransportUnsupported, Type: "kcp"}}
	Identify(s)
	if s.ID != "keep-me" || s.Fingerprint == "" || len(s.Unsupported) == 0 {
		t.Errorf("got %+v", s)
	}
	fresh := Identify(&Server{Protocol: Trojan, Host: "h", Port: 1, Password: "p"})
	if len(fresh.ID) != 36 {
		t.Errorf("no id minted: %q", fresh.ID)
	}
}

package rexapi

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"gorex/internal/directrelay"
	"gorex/internal/rex"
)

func TestDirectPairURL(t *testing.T) {
	c := DirectConfig{
		Enabled:   true,
		PublicURL: "https://203.0.113.10:7443",
		Token:     "tok123",
	}
	st := DirectStatus{Running: true, CertPin: "pinABC", SelfSigned: true}
	got := c.PairURL(st, "alice-laptop")
	if !strings.HasPrefix(got, "https://203.0.113.10:7443/#") {
		t.Fatalf("unexpected direct pair URL: %s", got)
	}
	if !strings.Contains(got, "k=tok123") || !strings.Contains(got, "p=pinABC") || !strings.Contains(got, "n=alice-laptop") {
		t.Fatalf("missing params in %s", got)
	}

	// CA-signed direct cert omits pin.
	stCA := DirectStatus{Running: true, CertPin: "pinABC", SelfSigned: false}
	gotCA := c.PairURL(stCA, "alice-laptop")
	if strings.Contains(gotCA, "p=") {
		t.Fatalf("CA-signed URL should omit pin: %s", gotCA)
	}

	// Relay URL uses /h/<host_id> and relay cert pin.
	cr := DirectConfig{
		Enabled:      true,
		RelayURL:     "https://relay.example.com:7443",
		HostID:       "host_12345678",
		RelayCertPin: "relayPinXYZ",
		Token:        "tok999",
	}
	gotRelay := cr.PairURL(DirectStatus{Running: true, RelayConnected: true}, "alice-laptop")
	if !strings.HasPrefix(gotRelay, "https://relay.example.com:7443/h/host_12345678/#") {
		t.Fatalf("unexpected relay pair URL: %s", gotRelay)
	}
	if !strings.Contains(gotRelay, "k=tok999") || !strings.Contains(gotRelay, "p=relayPinXYZ") {
		t.Fatalf("missing relay params in %s", gotRelay)
	}

	// Custom HostName overrides passed fallback in PairURL.
	cr.HostName = "gpu-node-1"
	gotNamed := cr.PairURL(DirectStatus{Running: true, RelayConnected: true}, "alice-laptop")
	if !strings.Contains(gotNamed, "n=gpu-node-1") || strings.Contains(gotNamed, "alice-laptop") {
		t.Fatalf("PairURL did not prefer custom HostName: %s", gotNamed)
	}

	// FleetPairURL requires Enabled + RelayTrust + RelayURL + RelaySecret.
	if cr.FleetPairURL("") != "" {
		t.Fatalf("FleetPairURL without RelayTrust/RelaySecret should be empty")
	}
	cr.RelaySecret = "test-relay-secret"
	cr.RelayCertPin = directrelay.CertPin([]byte("relay-cert"))
	if cr.FleetPairURL("") != "" {
		t.Fatalf("FleetPairURL with RelayTrust=false should be empty")
	}
	cr.RelayTrust = true
	gotFleet := cr.FleetPairURL("Home")
	if !strings.HasPrefix(gotFleet, "https://relay.example.com:7443/#r=test-relay-secret&p="+cr.RelayCertPin+"&n=Home") {
		t.Fatalf("unexpected FleetPairURL: %s", gotFleet)
	}
}

func TestDirectPairAddressSelectionAndBackwardCompat(t *testing.T) {
	validPin := directrelay.CertPin([]byte("pair-addr-relay-cert"))

	// PairAddressHostPort & URLHostIsIP cover domain, IPv4, IPv6, default ports, and secret stripping.
	for _, tc := range []struct {
		raw      string
		wantAddr string
		wantIP   bool
	}{
		{"https://relay.example.com:7443/#r=secret-value&p=" + validPin, "relay.example.com:7443", false},
		{"https://relay.example.com", "relay.example.com:443", false},
		{"https://203.0.113.10:7443/h/host_123/#k=tok-secret", "203.0.113.10:7443", true},
		{"https://203.0.113.10", "203.0.113.10:443", true},
		{"https://[2001:db8::1]:7443", "[2001:db8::1]:7443", true},
		{"https://[2001:db8::1]", "[2001:db8::1]:443", true},
		{"http://192.0.2.10", "192.0.2.10:80", true},
		{"wss://ddns.example.com", "ddns.example.com:443", false},
		{"", "", false},
		{"not-a-url", "", false},
		{"https://:7443", "", false},
	} {
		if got := PairAddressHostPort(tc.raw); got != tc.wantAddr {
			t.Errorf("PairAddressHostPort(%q) = %q, want %q", tc.raw, got, tc.wantAddr)
		}
		if got := URLHostIsIP(tc.raw); got != tc.wantIP {
			t.Errorf("URLHostIsIP(%q) = %v, want %v", tc.raw, got, tc.wantIP)
		}
	}

	// 1. Legacy IP-only direct.json without relay_pair_url loads and pairs as-is.
	dir := t.TempDir()
	legacyJSON := `{"enabled":true,"relay_url":"https://203.0.113.10:7443","relay_secret":"test-relay-secret","relay_cert_pin":"` + validPin + `","host_id":"host_legacy_1","host_name":"alice-laptop","relay_trust":true,"token":"tok-legacy"}`
	if err := os.WriteFile(filepath.Join(dir, "direct.json"), []byte(legacyJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	conf, err := LoadDirect(dir)
	if err != nil {
		t.Fatalf("LoadDirect legacy IP config: %v", err)
	}
	if conf.RelayPairURL != "" || conf.ResolvedRelayPairURL() != "https://203.0.113.10:7443" {
		t.Fatalf("legacy config pair URL = %q / %q", conf.RelayPairURL, conf.ResolvedRelayPairURL())
	}
	if got := conf.PairDisplayAddress(); got != "203.0.113.10:7443" {
		t.Fatalf("legacy PairDisplayAddress = %q, want 203.0.113.10:7443", got)
	}
	st := DirectStatus{Running: true, RelayConnected: true}
	ipHostQR := conf.PairURL(st, "fallback")
	ipFleetQR := conf.FleetPairURL("")
	if PairAddressHostPort(ipHostQR) != "203.0.113.10:7443" || PairAddressHostPort(ipFleetQR) != "203.0.113.10:7443" {
		t.Fatalf("IP-only QR host:port mismatch: host=%q fleet=%q", ipHostQR, ipFleetQR)
	}
	if !strings.Contains(ipHostQR, "k=tok-legacy") || !strings.Contains(ipHostQR, "p="+validPin) ||
		!strings.Contains(ipFleetQR, "#r=test-relay-secret&p="+validPin) {
		t.Fatalf("IP-only QR missing secret or pin: host=%q fleet=%q", ipHostQR, ipFleetQR)
	}

	// 2. Selecting a DDNS domain via RelayPairURL updates both #k= and #r= while preserving token, secret, and cert pin.
	conf.RelayPairURL = "  https://ddns.example.com:7443  "
	if err := SaveDirect(dir, conf); err != nil {
		t.Fatalf("SaveDirect with domain RelayPairURL: %v", err)
	}
	saved, err := LoadDirect(dir)
	if err != nil {
		t.Fatal(err)
	}
	if saved.RelayPairURL != "https://ddns.example.com:7443" || saved.RelayURL != "https://203.0.113.10:7443" {
		t.Fatalf("saved URLs = %+v", saved)
	}
	if saved.Token != "tok-legacy" || saved.HostID != "host_legacy_1" || saved.RelaySecret != "test-relay-secret" || saved.RelayCertPin != validPin {
		t.Fatalf("SaveDirect altered credentials: %+v", saved)
	}
	if got := saved.PairDisplayAddress(); got != "ddns.example.com:7443" {
		t.Fatalf("domain PairDisplayAddress = %q, want ddns.example.com:7443", got)
	}
	domHostQR := saved.PairURL(st, "fallback")
	domFleetQR := saved.FleetPairURL("")
	if !strings.HasPrefix(domHostQR, "https://ddns.example.com:7443/h/host_legacy_1/#") ||
		!strings.HasPrefix(domFleetQR, "https://ddns.example.com:7443/#r=test-relay-secret&p="+validPin) {
		t.Fatalf("domain QR mismatch: host=%q fleet=%q", domHostQR, domFleetQR)
	}
	if !strings.Contains(domHostQR, "k=tok-legacy") || !strings.Contains(domHostQR, "p="+validPin) {
		t.Fatalf("domain single-host QR dropped token or pin: %q", domHostQR)
	}

	// 3. Invalid RelayPairURL values (malformed, userinfo, secret fragment) are rejected.
	for _, bad := range []string{
		"not-a-url",
		"https://:7443",
		"https://user@ddns.example.com:7443",
		"https://ddns.example.com:7443/#r=secret",
		"https://ddns.example.com:7443/?foo=bar",
	} {
		badConf := saved
		badConf.RelayPairURL = bad
		if err := SaveDirect(dir, badConf); err == nil {
			t.Errorf("SaveDirect accepted invalid RelayPairURL %q", bad)
		}
	}

	// 4. CLI --pair-url sets and clears the QR pairing address cleanly.
	t.Setenv("GOREX_DIR", t.TempDir())
	var out, errOut bytes.Buffer
	if code := directMainIO([]string{
		"relay",
		"--url", "https://203.0.113.10:7443",
		"--pair-url", "https://ddns.example.com:7443",
		"--pin", validPin,
		"--secret", "cli-relay-secret",
		"--trust-relay",
	}, &out, &errOut); code != 0 {
		t.Fatalf("direct relay --pair-url exit=%d stderr=%q", code, errOut.String())
	}
	if !strings.Contains(out.String(), "qr address: ddns.example.com:7443") {
		t.Fatalf("direct relay status missing qr address: %q", out.String())
	}
	cliSaved, err := LoadDirect(StateDir())
	if err != nil {
		t.Fatal(err)
	}
	origToken, origHostID := cliSaved.Token, cliSaved.HostID

	out.Reset()
	errOut.Reset()
	if code := directMainIO([]string{"fleet-qr"}, &out, &errOut); code != 0 {
		t.Fatalf("fleet-qr exit=%d stderr=%q", code, errOut.String())
	}
	if !strings.Contains(out.String(), "https://ddns.example.com:7443/#r=cli-relay-secret&p="+validPin) {
		t.Fatalf("fleet-qr did not use --pair-url: %q", out.String())
	}

	// Clearing --pair-url falls back to the IP RelayURL while keeping token, host id, secret, and pin.
	out.Reset()
	errOut.Reset()
	if code := directMainIO([]string{
		"relay",
		"--url", "https://203.0.113.10:7443",
		"--pair-url", "",
		"--pin", validPin,
		"--secret", "cli-relay-secret",
		"--trust-relay",
	}, &out, &errOut); code != 0 {
		t.Fatalf("direct relay clear --pair-url exit=%d stderr=%q", code, errOut.String())
	}
	if !strings.Contains(out.String(), "qr address: 203.0.113.10:7443") {
		t.Fatalf("cleared --pair-url status missing IP qr address: %q", out.String())
	}
	cliAfter, err := LoadDirect(StateDir())
	if err != nil {
		t.Fatal(err)
	}
	if cliAfter.Token != origToken || cliAfter.HostID != origHostID || cliAfter.RelayPairURL != "" {
		t.Fatalf("clearing --pair-url altered credentials: %+v", cliAfter)
	}
	out.Reset()
	errOut.Reset()
	if code := directMainIO([]string{"fleet-qr"}, &out, &errOut); code != 0 {
		t.Fatalf("fleet-qr IP fallback exit=%d stderr=%q", code, errOut.String())
	}
	if !strings.Contains(out.String(), "https://203.0.113.10:7443/#r=cli-relay-secret&p="+validPin) {
		t.Fatalf("fleet-qr did not fall back to IP RelayURL: %q", out.String())
	}
}

func TestDirectCLIFleetFlagsAndQR(t *testing.T) {
	t.Setenv("GOREX_DIR", t.TempDir())
	validPin := directrelay.CertPin([]byte("cli-relay-cert"))

	var out, errOut bytes.Buffer
	code := directMainIO([]string{
		"relay",
		"--url", "https://relay.example.com:7443",
		"--pin", validPin,
		"--secret", "test-relay-secret",
		"--name", "gpu-node-1",
		"--trust-relay",
	}, &out, &errOut)
	if code != 0 {
		t.Fatalf("direct relay exit = %d, stderr=%q", code, errOut.String())
	}
	conf, err := LoadDirect(StateDir())
	if err != nil {
		t.Fatalf("LoadDirect: %v", err)
	}
	if conf.HostName != "gpu-node-1" || !conf.RelayTrust || conf.RelaySecret != "test-relay-secret" {
		t.Fatalf("saved direct config = %+v", conf)
	}
	if !strings.Contains(out.String(), "name: gpu-node-1") || !strings.Contains(out.String(), "relay fleet auth: enabled") {
		t.Fatalf("unexpected direct relay output: %q", out.String())
	}

	// direct fleet-qr outputs #r= URL.
	out.Reset()
	errOut.Reset()
	if code := directMainIO([]string{"fleet-qr", "--label", "Lab"}, &out, &errOut); code != 0 {
		t.Fatalf("direct fleet-qr exit = %d, stderr=%q", code, errOut.String())
	}
	if !strings.Contains(out.String(), "https://relay.example.com:7443/#r=test-relay-secret&p="+validPin+"&n=Lab") {
		t.Fatalf("fleet-qr output missing #r= URL: %q", out.String())
	}

	// direct qr --fleet outputs #r= URL too.
	out.Reset()
	errOut.Reset()
	if code := directMainIO([]string{"qr", "--fleet"}, &out, &errOut); code != 0 {
		t.Fatalf("direct qr --fleet exit = %d, stderr=%q", code, errOut.String())
	}
	if !strings.Contains(out.String(), "https://relay.example.com:7443/#r=test-relay-secret&p="+validPin) {
		t.Fatalf("qr --fleet output missing #r= URL: %q", out.String())
	}

	// Disabling --trust-relay makes fleet-qr fail cleanly.
	out.Reset()
	errOut.Reset()
	if code := directMainIO([]string{"relay", "--url", "https://relay.example.com:7443", "--secret", "test-relay-secret", "--trust-relay=false"}, &out, &errOut); code != 0 {
		t.Fatalf("disable trust-relay exit = %d, stderr=%q", code, errOut.String())
	}
	out.Reset()
	errOut.Reset()
	if code := directMainIO([]string{"fleet-qr"}, &out, &errOut); code == 0 {
		t.Fatalf("fleet-qr should fail when trust-relay is false; stdout=%q", out.String())
	}
}

func TestDirectTLSAndRelayGateway(t *testing.T) {
	sock, _ := startServer(t)
	c, err := rex.ConnectSocketKeepalive(sock)
	if err != nil {
		t.Fatal(err)
	}
	stateDir := t.TempDir()
	g, err := New(Options{Client: c, StateDir: stateDir})
	if err != nil {
		c.Close()
		t.Fatal(err)
	}
	defer g.Close()

	// 1. Direct TLS listener with auto-generated self-signed cert + Bearer token.
	token := NewLANToken()
	g.direct.apply(DirectConfig{
		Enabled:   true,
		Listen:    "127.0.0.1:0",
		PublicURL: "https://127.0.0.1:7443",
		Token:     token,
	})
	st := LoadDirectStatus(stateDir)
	if st.Listening == "" || !directrelay.ValidPin(st.CertPin) || !st.SelfSigned {
		t.Fatalf("unexpected direct status: %+v", st)
	}

	pinnedClient := &http.Client{
		Transport: &http.Transport{TLSClientConfig: directrelay.TLSConfigWithPin(st.CertPin)},
	}

	// Unauthenticated request gets 403.
	resp, err := pinnedClient.Get("https://" + st.Listening + "/api/help")
	if err != nil {
		t.Fatalf("GET unauthenticated: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("unauthenticated status = %d, want 403", resp.StatusCode)
	}

	// Authenticated WebSocket control handshake succeeds and advertises gorex.ordered_write.
	wsURL := "wss://" + st.Listening + "/api/control"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ws, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		Subprotocols:    []string{controlProtocol},
		HTTPHeader:      http.Header{"Authorization": []string{"Bearer " + token}},
		HTTPClient:      pinnedClient,
		CompressionMode: websocket.CompressionDisabled,
	})
	if resp != nil && resp.Body != nil {
		resp.Body.Close()
	}
	if err != nil {
		t.Fatalf("direct WS dial: %v", err)
	}
	features := assertControlHello(t, ctx, ws)
	if !slices.Contains(features, featureOrderedWrite) {
		t.Fatalf("welcome features %v missing %s", features, featureOrderedWrite)
	}
	_ = ws.Close(websocket.StatusNormalClosure, "")

	// 2. Stateless relay mode through directrelay.Server.
	relayDir := t.TempDir()
	relayCert, relayPin, err := directrelay.LoadOrCreateCert(relayDir, "relay", []string{"127.0.0.1"})
	if err != nil {
		t.Fatalf("relay cert: %v", err)
	}
	relay := directrelay.NewServer("relay-secret", nil)
	defer relay.Close()
	relaySrv := httptest.NewUnstartedServer(relay.Handler())
	relaySrv.TLS = &tls.Config{Certificates: []tls.Certificate{relayCert}}
	relaySrv.StartTLS()
	defer relaySrv.Close()

	hostID := NewHostID()
	g.direct.apply(DirectConfig{
		Enabled:      true,
		RelayURL:     relaySrv.URL,
		RelaySecret:  "relay-secret",
		RelayCertPin: relayPin,
		HostID:       hostID,
		Token:        token,
	})
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if relay.HostOnline(hostID) {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !relay.HostOnline(hostID) {
		t.Fatal("gateway did not connect to relay")
	}

	relayClient := &http.Client{
		Transport: &http.Transport{TLSClientConfig: directrelay.TLSConfigWithPin(relayPin)},
	}
	relayWSURL := "wss" + strings.TrimPrefix(relaySrv.URL, "https") + "/h/" + hostID + "/api/control"

	// Wrong token through relay is rejected by the host with 403.
	if _, rresp, err := websocket.Dial(ctx, relayWSURL, &websocket.DialOptions{
		Subprotocols:    []string{controlProtocol},
		HTTPHeader:      http.Header{"Authorization": []string{"Bearer wrong-token"}},
		HTTPClient:      relayClient,
		CompressionMode: websocket.CompressionDisabled,
	}); err == nil || (rresp != nil && rresp.StatusCode != http.StatusForbidden) {
		if rresp != nil && rresp.Body != nil {
			rresp.Body.Close()
		}
		t.Fatalf("expected 403 with wrong token, err=%v resp=%v", err, rresp)
	} else if rresp != nil && rresp.Body != nil {
		rresp.Body.Close()
	}

	// Valid token through relay completes full Rex control handshake.
	rws, rresp, err := websocket.Dial(ctx, relayWSURL, &websocket.DialOptions{
		Subprotocols:    []string{controlProtocol},
		HTTPHeader:      http.Header{"Authorization": []string{"Bearer " + token}},
		HTTPClient:      relayClient,
		CompressionMode: websocket.CompressionDisabled,
	})
	if rresp != nil && rresp.Body != nil {
		rresp.Body.Close()
	}
	if err != nil {
		t.Fatalf("relay WS dial: %v", err)
	}
	assertControlHello(t, ctx, rws)
	_ = rws.Close(websocket.StatusNormalClosure, "")
}

func assertControlHello(t *testing.T, ctx context.Context, ws *websocket.Conn) []string {
	t.Helper()
	hello := `{"type":"hello","api_revision":12,"api_min_revision":10}`
	if err := ws.Write(ctx, websocket.MessageText, []byte(hello)); err != nil {
		t.Fatalf("write hello: %v", err)
	}
	_, data, err := ws.Read(ctx)
	if err != nil {
		t.Fatalf("read welcome: %v", err)
	}
	var wel struct {
		Type     string   `json:"type"`
		Protocol string   `json:"protocol"`
		Features []string `json:"features"`
	}
	if err := json.Unmarshal(data, &wel); err != nil {
		t.Fatalf("unmarshal welcome: %v", err)
	}
	if wel.Type != "welcome" || wel.Protocol != controlProtocol {
		t.Fatalf("unexpected welcome: %+v", wel)
	}
	return wel.Features
}

func TestDirectFleetTokenPrivatePeerOnly(t *testing.T) {
	const (
		relaySecret = "test-relay-secret"
		hostID      = "host-abc-123"
	)
	fleetToken := directrelay.DeriveFleetToken(relaySecret, hostID)
	d := newDirectListener(nil, t.TempDir())
	d.conf = DirectConfig{
		Enabled:     true,
		Token:       "host-own-secret-token",
		RelayURL:    "https://relay.example.com:7443",
		RelaySecret: relaySecret,
		HostID:      hostID,
		RelayTrust:  true,
	}

	call := func(remoteAddr, transport, tok string) int {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "https://10.0.13.20:7443"+rexTunnelPath, nil)
		req.RemoteAddr = remoteAddr
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		w := httptest.NewRecorder()
		_, ok := d.admit(w, req, transport)
		if ok {
			return http.StatusOK
		}
		return w.Code
	}

	// Private RFC1918 and ULA peers on transportDirect are admitted with fleet token.
	for _, peer := range []string{"10.0.13.41:54321", "172.16.4.5:54321", "192.168.1.9:54321", "[::ffff:10.0.8.9]:54321", "[fd12:3456::1]:54321"} {
		if code := call(peer, transportDirect, fleetToken); code != http.StatusOK {
			t.Errorf("private peer %s on transportDirect = %d, want 200", peer, code)
		}
	}

	// Public, loopback, CGNAT, and proxy-TUN peers on transportDirect are rejected with 401.
	for _, peer := range []string{"203.0.113.5:54321", "127.0.0.1:54321", "[::1]:54321", "100.111.76.128:54321", "198.18.0.1:54321"} {
		if code := call(peer, transportDirect, fleetToken); code != http.StatusUnauthorized {
			t.Errorf("non-private peer %s on transportDirect = %d, want 401", peer, code)
		}
	}

	// transportRelay still admits fleet token regardless of peer IP.
	if code := call("203.0.113.5:54321", transportRelay, fleetToken); code != http.StatusOK {
		t.Errorf("transportRelay with fleet token = %d, want 200", code)
	}

	// Turning LANDirect off rejects fleet token on transportDirect even for private peers.
	off := false
	d.conf.LANDirect = &off
	if code := call("10.0.13.41:54321", transportDirect, fleetToken); code != http.StatusUnauthorized {
		t.Errorf("private peer with lan_direct=false = %d, want 401", code)
	}
	// Host's own per-host Token still succeeds.
	if code := call("10.0.13.41:54321", transportDirect, d.conf.Token); code != http.StatusOK {
		t.Errorf("private peer with host token = %d, want 200", code)
	}

	// Turning RelayTrust off rejects fleet token on both direct and relay.
	d.conf.LANDirect = nil
	d.conf.RelayTrust = false
	if code := call("10.0.13.41:54321", transportDirect, fleetToken); code != http.StatusUnauthorized {
		t.Errorf("private peer with RelayTrust=false = %d, want 401", code)
	}
	if code := call("203.0.113.5:54321", transportRelay, fleetToken); code != http.StatusUnauthorized {
		t.Errorf("transportRelay with RelayTrust=false = %d, want 401", code)
	}
}

func TestDirectRelayAutoLANListenerAndHint(t *testing.T) {
	sock, _ := startServer(t)
	c, err := rex.ConnectSocketKeepalive(sock)
	if err != nil {
		t.Fatal(err)
	}
	stateDir := t.TempDir()
	g, err := New(Options{Client: c, StateDir: stateDir, RexSocket: sock})
	if err != nil {
		c.Close()
		t.Fatal(err)
	}
	defer g.Close()

	relayDir := t.TempDir()
	relayCert, relayPin, err := directrelay.LoadOrCreateCert(relayDir, "relay", []string{"127.0.0.1"})
	if err != nil {
		t.Fatalf("relay cert: %v", err)
	}
	relay := directrelay.NewServer("relay-secret", nil)
	defer relay.Close()
	relaySrv := httptest.NewUnstartedServer(relay.Handler())
	relaySrv.TLS = &tls.Config{Certificates: []tls.Certificate{relayCert}}
	relaySrv.StartTLS()
	defer relaySrv.Close()

	hostID := NewHostID()
	token := NewLANToken()
	// 1. Relay-only config with default LANDirect=nil automatically starts local TLS listener.
	g.direct.apply(DirectConfig{
		Enabled:      true,
		RelayURL:     relaySrv.URL,
		RelaySecret:  "relay-secret",
		RelayCertPin: relayPin,
		HostID:       hostID,
		Token:        token,
	})
	st := LoadDirectStatus(stateDir)
	if st.Listening == "" || !directrelay.ValidPin(st.CertPin) {
		t.Fatalf("expected auto LAN Direct TLS listener, got status %+v", st)
	}
	waitFor(t, "relay host online", func() bool { return relay.HostOnline(hostID) })

	// Authenticated GET /api/v1/lan-hint over relay succeeds with 200 OK.
	relayHTTP := &http.Client{
		Transport: &http.Transport{TLSClientConfig: directrelay.TLSConfigWithPin(relayPin)},
	}
	t.Cleanup(relayHTTP.CloseIdleConnections)
	hintURL := relaySrv.URL + "/h/" + hostID + lanHintPath
	req, _ := http.NewRequest(http.MethodGet, hintURL, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := relayHTTP.Do(req)
	if err != nil {
		t.Fatalf("GET lan-hint over relay: %v", err)
	}
	var hint struct {
		OK        bool     `json:"ok"`
		LANAddrs  []string `json:"lan_addrs"`
		DirectPin string   `json:"direct_pin"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&hint); err != nil {
		resp.Body.Close()
		t.Fatalf("decode lan-hint: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !hint.OK {
		t.Fatalf("lan-hint status=%d body=%+v", resp.StatusCode, hint)
	}
	if len(st.LANAddrs) > 0 && (len(hint.LANAddrs) == 0 || hint.DirectPin != st.CertPin) {
		t.Fatalf("lan-hint mismatch: got %+v, status %+v", hint, st)
	}

	// Unauthenticated GET /api/v1/lan-hint returns 401.
	unauthResp, err := relayHTTP.Get(hintURL)
	if err != nil {
		t.Fatalf("unauth GET lan-hint: %v", err)
	}
	unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauth lan-hint status = %d, want 401", unauthResp.StatusCode)
	}

	// POST /api/v1/lan-hint returns 405.
	postReq, _ := http.NewRequest(http.MethodPost, hintURL, nil)
	postReq.Header.Set("Authorization", "Bearer "+token)
	postResp, err := relayHTTP.Do(postReq)
	if err != nil {
		t.Fatalf("POST lan-hint: %v", err)
	}
	postResp.Body.Close()
	if postResp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST lan-hint status = %d, want 405", postResp.StatusCode)
	}

	// 2. Disabling LANDirect binds zero TCP listeners and clears LANAddrs.
	off := false
	g.direct.apply(DirectConfig{
		Enabled:      true,
		RelayURL:     relaySrv.URL,
		RelaySecret:  "relay-secret",
		RelayCertPin: relayPin,
		HostID:       hostID,
		Token:        token,
		LANDirect:    &off,
	})
	stOff := LoadDirectStatus(stateDir)
	if stOff.Listening != "" || len(stOff.LANAddrs) != 0 {
		t.Fatalf("expected no listener when lan_direct=false, got %+v", stOff)
	}
}

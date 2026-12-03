package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"gorex/internal/rexapi"
	"gorex/locales"
)

// TestLocalPairQRWebTab: the local network's pair dialog offers the web
// page's code beside this address's, and allows the page from there, with
// the pairing token and the certificate's hash kept off the screen.
func TestLocalPairQRWebTab(t *testing.T) {
	isolateSettings(t, "")
	previousOrigin := rexapi.WebOrigin
	rexapi.WebOrigin = "https://web.example.com"
	t.Cleanup(func() { rexapi.WebOrigin = previousOrigin })
	registerFonts()
	dir := rexapi.StateDir()
	section, remote, qr := settingsUI.section, remoteUI, remoteUI.pairQR
	t.Cleanup(func() { settingsUI.section, remoteUI, remoteUI.pairQR = section, remote, qr })

	const token, hash = "token-for-the-test", "hash-for-the-test"
	a := &App{}
	settingsUI.section = "server"
	remoteUI.lan = rexapi.LANConfig{Enabled: true, Listen: "192.168.1.20:7297", Allow: []string{"192.168.1.0/24"}, Token: token}
	remoteUI.lanStatus = rexapi.LANStatus{
		Running: true, Listening: "192.168.1.20:7297",
		WTListening: "192.168.1.20:7298", WTCertHash: hash,
	}
	tt := ui.NewTester(a.settingsView, 780, 1400)
	tt.Frame()
	a.openLocalPairQR()
	tt.Frame()
	tt.Frame()

	page := remoteUI.pairQR
	if page == nil || page.webImage == nil {
		t.Fatalf("no web code for a listener with a WebTransport leg: %+v", page)
	}
	if !tt.HasText(locales.HostsPairCodePage()) {
		t.Fatalf("no web tab in %q", tt.Texts())
	}
	if page.webTrusted {
		t.Fatalf("the page is trusted with no web.json")
	}

	// The web tab: the page's code and the button that allows the page.
	if err := tt.Click(locales.HostsPairCodePage()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Frame()
	if page.tab != 1 {
		t.Fatalf("the web tab was not chosen: %d", page.tab)
	}
	for _, s := range []string{locales.HostsPairWebHint(rexapi.WebOrigin), locales.HostsPairWebTrust(rexapi.WebOrigin), locales.HostsPairWebOpen()} {
		if !tt.HasText(s) {
			t.Fatalf("no %q in %q", s, tt.Texts())
		}
	}
	for _, s := range tt.Texts() {
		if strings.Contains(s, token) || strings.Contains(s, hash) {
			t.Errorf("the pairing token or the hash is on the screen: %q", s)
		}
	}

	if err := tt.Click(locales.HostsPairWebTrust(rexapi.WebOrigin)); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Frame()
	if c, err := rexapi.LoadWeb(dir); err != nil || len(c.Origins) != 1 || c.Origins[0] != rexapi.WebOrigin {
		t.Fatalf("web.json after allowing: %+v, %v", c, err)
	}
	if !tt.HasText(locales.HostsPairWebTrusted()) {
		t.Fatalf("no trusted line in %q", tt.Texts())
	}

	// The button the page is usually opened with opens the same link the
	// code holds, token and all.
	opened := ""
	old := openWebLink
	openWebLink = func(u string) error { opened = u; return nil }
	t.Cleanup(func() { openWebLink = old })
	if err := tt.Click(locales.HostsPairWebOpen()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	want := remoteUI.lan.WebPairURL(remoteUI.lanStatus, rexapi.WebOrigin)
	if opened != want || !strings.Contains(opened, "k="+token) || !strings.Contains(opened, "wt=sha256-"+hash) {
		t.Fatalf("opened %q, want %q", opened, want)
	}

	// A browser that will not open says so.
	openWebLink = func(string) error { return errors.New("no browser") }
	if err := tt.Click(locales.HostsPairWebOpen()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Frame()
	if !tt.HasText(locales.HostsPairWebOpenFailed("no browser")) {
		t.Fatalf("no failure line in %q", tt.Texts())
	}
}

// TestHostPairQRAddressDisplay verifies that the pairing QR dialog displays the
// exact host:port and Domain/IP badge while keeping #r= and #k= fragments off screen.
func TestHostPairQRAddressDisplay(t *testing.T) {
	isolateSettings(t, "")
	registerFonts()
	section, remote, qr := settingsUI.section, remoteUI, remoteUI.pairQR
	t.Cleanup(func() { settingsUI.section, remoteUI, remoteUI.pairQR = section, remote, qr })

	const secret, token = "secret-fleet-fragment", "secret-host-token"
	a := &App{}
	settingsUI.section = "server"
	remoteUI.direct = rexapi.DirectConfig{
		Enabled:      true,
		RelayURL:     "https://203.0.113.10:7443",
		RelayPairURL: "https://ddns.example.com",
		RelaySecret:  secret,
		HostID:       "host_qr_1",
		HostName:     "dev-box-1",
		RelayTrust:   true,
		Token:        token,
	}
	remoteUI.directStatus = rexapi.DirectStatus{Running: true, RelayConnected: true}

	tt := ui.NewTester(a.settingsView, 780, 1400)
	tt.Frame()
	a.openDirectPairQR()
	tt.Frame()
	tt.Frame()

	for _, want := range []string{
		locales.RemoteDirectQRAddress(),
		"ddns.example.com:443",
		locales.RemoteDirectAddrDomain(),
		"https://ddns.example.com/",
	} {
		if !tt.HasText(want) {
			t.Errorf("Fleet QR dialog missing %q in %q", want, tt.Texts())
		}
	}
	for _, s := range tt.Texts() {
		if strings.Contains(s, secret) || strings.Contains(s, token) {
			t.Errorf("secret leaked onto QR dialog: %q", s)
		}
	}
}

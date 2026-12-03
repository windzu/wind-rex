package rexapi

import (
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"gorex/internal/directrelay"
)

// DirectPort is the default TLS port for direct cellular access.
const DirectPort = 7443

// DirectConfig configures the gateway's native TLS direct listener and/or
// outbound stateless relay tunnel, stored in direct.json.
type DirectConfig struct {
	Enabled bool `json:"enabled"`
	// Listen is the local TCP bind address for direct TLS (e.g. ":7443").
	// Empty disables the local TLS listener when only RelayURL is used.
	Listen string `json:"listen,omitempty"`
	// PublicURL is the externally reachable https:// address advertised in
	// direct pairing QR codes (e.g. "https://203.0.113.10:7443").
	PublicURL string `json:"public_url,omitempty"`
	// Token is the 256-bit Bearer token required on every direct/relay request.
	Token string `json:"token,omitempty"`
	// CertFile and KeyFile optionally supply a CA-signed TLS certificate pair.
	// When empty, a self-signed ECDSA P-256 certificate is generated and pinned.
	CertFile string `json:"cert_file,omitempty"`
	KeyFile  string `json:"key_file,omitempty"`

	// RelayURL, when set, connects this host outbound to a windrex-relay server.
	RelayURL string `json:"relay_url,omitempty"`
	// RelayPairURL optionally overrides the relay base URL written into
	// single-host (#k=) and Relay Fleet (#r=) pairing QR codes (for example, a
	// DDNS domain when the host connects via IP, or a static IP directly). When
	// empty, pairing QR codes use RelayURL.
	RelayPairURL string `json:"relay_pair_url,omitempty"`
	RelaySecret  string `json:"relay_secret,omitempty"`
	RelayCertPin string `json:"relay_cert_pin,omitempty"`
	// HostID identifies this host on the relay (/h/<HostID>). Auto-generated once.
	HostID string `json:"host_id,omitempty"`
	// HostName optionally overrides the display name reported to the relay
	// directory and embedded in single-host pairing QR codes. When empty, falls
	// back to the sanitized local hostname.
	HostName string `json:"host_name,omitempty"`
	// RelayTrust opts this host into Relay Fleet auto-discovery: clients holding
	// the shared RelaySecret may authenticate over transportRelay (and private
	// RFC1918/ULA transportDirect peers when LANDirect is enabled, per NET-011)
	// using the deterministic per-host derived fleet token.
	RelayTrust bool `json:"relay_trust,omitempty"`
	// LANDirect controls whether a relay-enabled host also binds a local Direct
	// TLS listener and advertises private LAN upgrade hints (NET-011). When nil,
	// it defaults to enabled.
	LANDirect *bool `json:"lan_direct,omitempty"`
}

// LANDirectEnabled reports whether local LAN Direct TLS advertising and
// private-peer upgrade are enabled (true by default when omitted).
func (c DirectConfig) LANDirectEnabled() bool {
	return c.LANDirect == nil || *c.LANDirect
}

// DirectStatus records runtime state of the direct/relay transport in direct-status.json.
type DirectStatus struct {
	Running        bool      `json:"running"`
	Listening      string    `json:"listening,omitempty"`
	LANAddrs       []string  `json:"lan_addrs,omitempty"`
	CertPin        string    `json:"cert_pin,omitempty"`
	SelfSigned     bool      `json:"self_signed,omitempty"`
	RelayConnected bool      `json:"relay_connected,omitempty"`
	RelayError     string    `json:"relay_error,omitempty"`
	Error          string    `json:"error,omitempty"`
	Updated        time.Time `json:"updated"`
}

func directConfPath(dir string) string   { return filepath.Join(dir, "direct.json") }
func directStatusPath(dir string) string { return filepath.Join(dir, "direct-status.json") }

// NewHostID generates a 128-bit base64url relay host identifier.
func NewHostID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// LoadDirect reads direct.json from dir; a missing file defaults to disabled.
func LoadDirect(dir string) (DirectConfig, error) {
	var c DirectConfig
	b, err := os.ReadFile(directConfPath(dir))
	if errors.Is(err, os.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return c, fmt.Errorf("%s: %w", directConfPath(dir), err)
	}
	return c, nil
}

// SaveDirect validates c, populates Token and HostID if missing, and writes direct.json.
func SaveDirect(dir string, c DirectConfig) error {
	c.HostName = directrelay.SanitizeHostName(c.HostName)
	c.RelayURL = strings.TrimSpace(c.RelayURL)
	c.RelayPairURL = strings.TrimSpace(c.RelayPairURL)
	c.PublicURL = strings.TrimSpace(c.PublicURL)
	if err := c.check(); err != nil {
		return err
	}
	if c.Token == "" {
		if old, err := LoadDirect(dir); err == nil && old.Token != "" {
			c.Token = old.Token
		} else {
			c.Token = NewLANToken()
		}
	}
	if c.RelayURL != "" && c.HostID == "" {
		if old, err := LoadDirect(dir); err == nil && old.HostID != "" {
			c.HostID = old.HostID
		} else {
			c.HostID = NewHostID()
		}
	}
	return writeJSON(directConfPath(dir), c)
}

// LoadDirectStatus reads direct-status.json from dir.
func LoadDirectStatus(dir string) DirectStatus {
	var s DirectStatus
	if b, err := os.ReadFile(directStatusPath(dir)); err == nil {
		_ = json.Unmarshal(b, &s)
	}
	return s
}

func saveDirectStatus(dir string, s DirectStatus) {
	s.Updated = time.Now()
	if err := writeJSON(directStatusPath(dir), s); err != nil {
		logf("direct: %v", err)
	}
}

func (c DirectConfig) check() error {
	if c.Listen != "" {
		if _, port, err := net.SplitHostPort(c.Listen); err != nil || port == "" {
			return fmt.Errorf("listen address %q is not host:port", c.Listen)
		}
	}
	if c.PublicURL != "" {
		u, err := url.Parse(strings.TrimSpace(c.PublicURL))
		if err != nil || u.Scheme != "https" || u.Host == "" {
			return fmt.Errorf("public_url %q must be an https://host[:port] URL", c.PublicURL)
		}
	}
	if (c.CertFile == "") != (c.KeyFile == "") {
		return errors.New("cert_file and key_file must be set together")
	}
	if c.RelayURL != "" {
		u, err := url.Parse(strings.TrimSpace(c.RelayURL))
		if err != nil || (u.Scheme != "https" && u.Scheme != "wss" && u.Scheme != "http" && u.Scheme != "ws") || u.Host == "" || u.Hostname() == "" {
			return fmt.Errorf("relay_url %q must be an https:// or wss:// URL", c.RelayURL)
		}
		if c.RelayCertPin != "" && !directrelay.ValidPin(c.RelayCertPin) {
			return errors.New("relay_cert_pin is not a valid base64url SHA-256 certificate pin")
		}
		if c.HostID != "" && !directrelay.ValidHostID(c.HostID) {
			return errors.New("host_id is invalid")
		}
	}
	if c.RelayPairURL != "" {
		u, err := url.Parse(strings.TrimSpace(c.RelayPairURL))
		if err != nil || (u.Scheme != "https" && u.Scheme != "wss" && u.Scheme != "http" && u.Scheme != "ws") ||
			u.Host == "" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return fmt.Errorf("relay_pair_url %q must be an https://host[:port] URL", c.RelayPairURL)
		}
	}
	return nil
}

// PairAddressHostPort extracts the canonical host:port written into a pairing
// URL (defaulting to 443 for https/wss and 80 for http/ws), stripping any path,
// query, credentials, or secret fragment. Returns "" for invalid or empty input.
func PairAddressHostPort(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if idx := strings.IndexByte(s, '#'); idx >= 0 {
		s = s[:idx]
	}
	u, err := url.Parse(s)
	if err != nil || u.Hostname() == "" {
		return ""
	}
	port := u.Port()
	if port == "" {
		switch strings.ToLower(u.Scheme) {
		case "https", "wss":
			port = "443"
		case "http", "ws":
			port = "80"
		default:
			return ""
		}
	}
	return net.JoinHostPort(u.Hostname(), port)
}

// URLHostIsIP reports whether raw's URL hostname is a numeric IP literal (IPv4 or IPv6).
func URLHostIsIP(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" {
		return false
	}
	if idx := strings.IndexByte(s, '#'); idx >= 0 {
		s = s[:idx]
	}
	u, err := url.Parse(s)
	if err != nil || u.Hostname() == "" {
		return false
	}
	return net.ParseIP(u.Hostname()) != nil
}

// ResolvedRelayPairURL returns the relay base URL written into pairing QR
// codes: RelayPairURL when configured, otherwise RelayURL. Returns "" when
// RelayURL is empty.
func (c DirectConfig) ResolvedRelayPairURL() string {
	if strings.TrimSpace(c.RelayURL) == "" {
		return ""
	}
	if pair := strings.TrimSpace(c.RelayPairURL); pair != "" {
		return pair
	}
	return strings.TrimSpace(c.RelayURL)
}

// ActivePairBaseURL returns the base URL targeted by pairing QR codes for c:
// ResolvedRelayPairURL in relay mode, else PublicURL in direct TLS mode.
func (c DirectConfig) ActivePairBaseURL() string {
	if pair := c.ResolvedRelayPairURL(); pair != "" {
		return pair
	}
	return strings.TrimSpace(c.PublicURL)
}

// PairDisplayAddress returns the exact host:port written into pairing QR codes
// for c (e.g. "relay.example.com:7443" or "203.0.113.10:7443"), or "" when no
// valid relay or direct public URL is configured.
func (c DirectConfig) PairDisplayAddress() string {
	return PairAddressHostPort(c.ActivePairBaseURL())
}

// ResolvedHostName returns the sanitized custom HostName when set, else the
// sanitized fallback (or local OS hostname without a trailing .local suffix).
func (c DirectConfig) ResolvedHostName(fallback string) string {
	if name := directrelay.SanitizeHostName(c.HostName); name != "" {
		return name
	}
	if name := directrelay.SanitizeHostName(fallback); name != "" {
		return name
	}
	h, err := os.Hostname()
	if err != nil {
		return ""
	}
	h = strings.TrimSpace(h)
	const suffix = ".local"
	if len(h) > len(suffix) && strings.EqualFold(h[len(h)-len(suffix):], suffix) {
		h = h[:len(h)-len(suffix)]
	}
	return directrelay.SanitizeHostName(h)
}

// PairURL returns the pairing URL for iOS (including fragment token, optional
// leaf certificate pin, and optional host display name).
func (c DirectConfig) PairURL(s DirectStatus, hostName string) string {
	if !c.Enabled || c.Token == "" {
		return ""
	}
	var base, pin string
	switch {
	case c.RelayURL != "" && c.HostID != "":
		u, err := directrelay.RelayClientBaseURL(c.ResolvedRelayPairURL(), c.HostID)
		if err != nil {
			return ""
		}
		base = u
		pin = c.RelayCertPin
	case c.PublicURL != "":
		base = strings.TrimRight(strings.TrimSpace(c.PublicURL), "/")
		if s.SelfSigned {
			pin = s.CertPin
		}
	default:
		return ""
	}
	q := url.Values{}
	q.Set("k", c.Token)
	if pin != "" {
		q.Set("p", pin)
	}
	if name := directrelay.SanitizeHostName(c.HostName); name != "" {
		q.Set("n", name)
	} else if hostName = strings.TrimSpace(hostName); hostName != "" {
		q.Set("n", hostName)
	}
	return base + "/#" + q.Encode()
}

// FleetPairURL returns the one-scan Relay Fleet URL (#r=...) when relay mode
// is enabled with a relay secret and RelayTrust is on.
func (c DirectConfig) FleetPairURL(label string) string {
	pairBase := c.ResolvedRelayPairURL()
	if !c.Enabled || !c.RelayTrust || pairBase == "" || strings.TrimSpace(c.RelaySecret) == "" {
		return ""
	}
	u, err := directrelay.FormatFleetURL(pairBase, c.RelaySecret, c.RelayCertPin, label)
	if err != nil {
		return ""
	}
	return u
}

type directListener struct {
	g   *Gateway
	dir string

	mu         sync.Mutex
	conf       DirectConfig
	applied    bool
	ln         *trackedListener
	boundPort  int
	tunnel     *directrelay.TunnelListener
	certPin    string
	selfSigned bool
	relayOK    bool
	relayErr   string
	err        string
}

func newDirectListener(g *Gateway, dir string) *directListener {
	return &directListener{g: g, dir: dir}
}

func sameDirect(a, b DirectConfig) bool {
	aLAN, bLAN := a.LANDirectEnabled(), b.LANDirectEnabled()
	a.LANDirect, b.LANDirect = nil, nil
	return a == b && aLAN == bLAN
}

func (d *directListener) apply(c DirectConfig) {
	err := c.check()
	if err == nil && c.Enabled && c.Token == "" {
		c.Token = NewLANToken()
		_ = writeJSON(directConfPath(d.dir), c)
	}
	if err == nil && c.Enabled && c.RelayURL != "" && c.HostID == "" {
		c.HostID = NewHostID()
		_ = writeJSON(directConfPath(d.dir), c)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.applied && sameDirect(d.conf, c) {
		return
	}
	tokenChanged := d.applied && d.conf.Token != c.Token
	trustRevoked := d.applied && d.conf.RelayTrust && !c.RelayTrust
	directChanged := !d.applied || d.conf.Enabled != c.Enabled || d.conf.Listen != c.Listen ||
		d.conf.CertFile != c.CertFile || d.conf.KeyFile != c.KeyFile || d.conf.PublicURL != c.PublicURL ||
		(d.conf.RelayURL != "") != (c.RelayURL != "") || d.conf.LANDirectEnabled() != c.LANDirectEnabled()
	relayChanged := !d.applied || d.conf.Enabled != c.Enabled || d.conf.RelayURL != c.RelayURL ||
		d.conf.RelaySecret != c.RelaySecret || d.conf.RelayCertPin != c.RelayCertPin || d.conf.HostID != c.HostID ||
		d.conf.HostName != c.HostName || d.conf.RelayTrust != c.RelayTrust || directChanged

	d.applied = true
	d.conf = c
	if err != nil {
		d.err = err.Error()
		d.closeLocked()
		d.reportLocked()
		return
	}
	d.err = ""
	if !c.Enabled {
		d.closeLocked()
		d.reportLocked()
		return
	}

	if directChanged {
		d.closeDirectLocked()
		switch {
		case c.Listen != "":
			if err := d.startDirectLocked(c, c.Listen, false); err != nil {
				d.err = err.Error()
				logf("direct: %v", err)
			}
		case c.RelayURL != "" && c.LANDirectEnabled():
			if err := d.startDirectLocked(c, fmt.Sprintf(":%d", DirectPort), true); err != nil {
				logf("direct lan listener: %v", err)
			}
		}
	} else if (tokenChanged || trustRevoked) && d.ln != nil {
		d.ln.closeConns()
	}

	if relayChanged || (tokenChanged && d.tunnel != nil) {
		d.closeRelayLocked()
		if c.RelayURL != "" {
			if err := d.startRelayLocked(c); err != nil {
				d.relayErr = err.Error()
				logf("direct relay: %v", err)
			}
		}
	}
	d.reportLocked()
}

func (d *directListener) startDirectLocked(c DirectConfig, listenAddr string, fallbackEphemeral bool) error {
	var (
		cert       tls.Certificate
		pin        string
		selfSigned bool
		err        error
	)
	if c.CertFile != "" {
		cert, pin, err = directrelay.LoadCertPair(c.CertFile, c.KeyFile)
	} else {
		var hosts []string
		if u, uerr := url.Parse(c.PublicURL); uerr == nil && u.Hostname() != "" {
			hosts = append(hosts, u.Hostname())
		}
		cert, pin, err = directrelay.LoadOrCreateCert(d.dir, "direct", hosts)
		selfSigned = true
	}
	if err != nil {
		return err
	}
	rawLn, err := net.Listen("tcp", listenAddr)
	if err != nil && fallbackEphemeral {
		rawLn, err = net.Listen("tcp", ":0")
	}
	if err != nil {
		return err
	}
	tlsLn := tls.NewListener(rawLn, &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{cert},
	})
	tl := newTrackedListener(tlsLn)
	d.ln = tl
	d.boundPort = 0
	if ta, ok := rawLn.Addr().(*net.TCPAddr); ok {
		d.boundPort = ta.Port
	}
	d.certPin = pin
	d.selfSigned = selfSigned
	go func() {
		if err := d.g.serveOn(tl, transportDirect); err != nil {
			logf("direct: %v", err)
		}
	}()
	logf("direct: listening on https://%s", rawLn.Addr())
	return nil
}

func (d *directListener) startRelayLocked(c DirectConfig) error {
	var (
		lanAddrsFunc func() []string
		directPin    string
	)
	if c.LANDirectEnabled() && d.ln != nil && d.boundPort > 0 && d.certPin != "" {
		port := d.boundPort
		lanAddrsFunc = func() []string { return directrelay.CollectLANAddrs(port) }
		directPin = d.certPin
	}
	tl, err := directrelay.StartTunnel(directrelay.ClientConfig{
		RelayURL:     c.RelayURL,
		HostID:       c.HostID,
		HostName:     c.HostName,
		Secret:       c.RelaySecret,
		CertPin:      c.RelayCertPin,
		FleetAuth:    c.RelayTrust,
		LANAddrsFunc: lanAddrsFunc,
		DirectPin:    directPin,
		OnStatus: func(connected bool, statusErr error) {
			d.mu.Lock()
			d.relayOK = connected
			if statusErr != nil {
				d.relayErr = statusErr.Error()
			} else if connected {
				d.relayErr = ""
			}
			d.reportLocked()
			d.mu.Unlock()
		},
	})
	if err != nil {
		return err
	}
	d.tunnel = tl
	go func() {
		if err := d.g.serveOn(tl, transportRelay); err != nil {
			logf("direct relay: %v", err)
		}
	}()
	logf("direct: connecting to relay %s as %s", c.RelayURL, c.HostID)
	return nil
}

func (d *directListener) closeDirectLocked() {
	if d.ln != nil {
		d.ln.Close()
		d.ln = nil
	}
	d.boundPort = 0
	d.certPin = ""
	d.selfSigned = false
}

func (d *directListener) closeRelayLocked() {
	if d.tunnel != nil {
		d.tunnel.Close()
		d.tunnel = nil
	}
	d.relayOK = false
	d.relayErr = ""
}

func (d *directListener) closeLocked() {
	d.closeDirectLocked()
	d.closeRelayLocked()
}

func (d *directListener) close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.closeLocked()
	saveDirectStatus(d.dir, DirectStatus{})
}

func (d *directListener) lanHint() ([]string, string) {
	d.mu.Lock()
	enabled := d.conf.Enabled && d.conf.LANDirectEnabled()
	port := d.boundPort
	pin := d.certPin
	hasLn := d.ln != nil
	d.mu.Unlock()
	if !enabled || !hasLn || port <= 0 || !directrelay.ValidPin(pin) {
		return nil, ""
	}
	addrs := directrelay.CollectLANAddrs(port)
	if len(addrs) == 0 {
		return nil, ""
	}
	return addrs, pin
}

func (d *directListener) reportLocked() {
	s := DirectStatus{
		Running:        true,
		CertPin:        d.certPin,
		SelfSigned:     d.selfSigned,
		RelayConnected: d.relayOK,
		RelayError:     d.relayErr,
		Error:          d.err,
	}
	if d.ln != nil {
		s.Listening = d.ln.Addr().String()
		if d.conf.LANDirectEnabled() && d.boundPort > 0 {
			s.LANAddrs = directrelay.CollectLANAddrs(d.boundPort)
		}
	}
	saveDirectStatus(d.dir, s)
}

// admit validates the 256-bit Bearer token for direct TLS and stateless relay callers.
// When RelayTrust is enabled, it also accepts the per-host HMAC-SHA256 derived
// fleet token on transportRelay, and on transportDirect strictly when LANDirect
// is enabled and the TCP peer IP is a private RFC1918 or ULA address (NET-011).
func (d *directListener) admit(w http.ResponseWriter, r *http.Request, transport string) (map[string]any, bool) {
	d.mu.Lock()
	token := d.conf.Token
	relayTrust := d.conf.RelayTrust
	relaySecret := d.conf.RelaySecret
	hostID := d.conf.HostID
	lanDirect := d.conf.LANDirectEnabled()
	d.mu.Unlock()
	admitted := tokenMatches(r, token)
	if !admitted && relayTrust && relaySecret != "" && hostID != "" {
		allowFleet := transport == transportRelay
		if !allowFleet && transport == transportDirect && lanDirect {
			if ip, ok := directrelay.ParsePeerIP(r.RemoteAddr); ok && directrelay.IsPrivateLANIP(ip) {
				allowFleet = true
			}
		}
		if allowFleet {
			fleetToken := directrelay.DeriveFleetToken(relaySecret, hostID)
			admitted = tokenMatches(r, fleetToken)
		}
	}
	if !admitted {
		if r.URL.Path == rexTunnelPath || r.URL.Path == lanHintPath {
			w.Header().Set("WWW-Authenticate", `Bearer realm="windrex"`)
			writeError(w, http.StatusUnauthorized, "WindRex needs this device's pairing token")
			return nil, false
		}
		writeRefusal(w, "WindRex needs this device's pairing token")
		return nil, false
	}
	remote := r.RemoteAddr
	if host, _, err := net.SplitHostPort(remote); err == nil && host != "" {
		remote = host
	}
	return map[string]any{
		"kind":        "device",
		"transport":   transport,
		"remote_addr": remote,
		"display":     transport + ":" + remote,
	}, true
}

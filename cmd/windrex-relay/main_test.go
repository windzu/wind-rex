package main

import (
	"bytes"
	"errors"
	"flag"
	"strings"
	"testing"
)

func mapGetenv(env map[string]string) func(string) string {
	return func(k string) string {
		return env[k]
	}
}

func TestPortSuffix(t *testing.T) {
	cases := []struct {
		listen string
		want   string
	}{
		{":7443", ":7443"},
		{"0.0.0.0:8443", ":8443"},
		{"[::]:7443", ":7443"},
		{":443", ""},
		{"[::]:443", ""},
		{"invalid", ""},
	}
	for _, tc := range cases {
		if got := portSuffix(tc.listen); got != tc.want {
			t.Errorf("portSuffix(%q) = %q, want %q", tc.listen, got, tc.want)
		}
	}
}

func TestParseEnvBool(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{"1", true},
		{"true", true},
		{"TRUE", true},
		{"True", true},
		{"yes", true},
		{"YES", true},
		{"Yes", true},
		{"  true  ", true},
		{"\t1\n", true},
		{"", false},
		{"   ", false},
		{"0", false},
		{"false", false},
		{"FALSE", false},
		{"no", false},
		{"NO", false},
		{"off", false},
		{"on", false},
		{"2", false},
		{"invalid", false},
	}
	for _, tc := range cases {
		if got := parseEnvBool(tc.in); got != tc.want {
			t.Errorf("parseEnvBool(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestParseConfigDefaults(t *testing.T) {
	cfg, err := parseConfig(nil, "/home/alice/.config/windrex-relay", nil, &bytes.Buffer{})
	if err != nil {
		t.Fatalf("parseConfig(nil) error: %v", err)
	}
	want := relayConfig{
		listen:    ":7443",
		dataDir:   "/home/alice/.config/windrex-relay",
		certFile:  "",
		keyFile:   "",
		hosts:     "",
		secret:    "",
		plainHTTP: false,
	}
	if cfg != want {
		t.Fatalf("defaults = %+v, want %+v", cfg, want)
	}

	// Blank/whitespace env vars fall back to defaults for listen and data-dir.
	cfg, err = parseConfig(nil, "/home/alice/.config/windrex-relay", mapGetenv(map[string]string{
		"WINDREX_RELAY_LISTEN":   "   ",
		"WINDREX_RELAY_DATA_DIR": "\t",
		"WINDREX_RELAY_HTTP":     "false",
	}), &bytes.Buffer{})
	if err != nil {
		t.Fatalf("parseConfig(whitespace env) error: %v", err)
	}
	if cfg != want {
		t.Fatalf("whitespace env = %+v, want %+v", cfg, want)
	}
}

func TestParseConfigFromEnv(t *testing.T) {
	env := map[string]string{
		"WINDREX_RELAY_LISTEN":   " 127.0.0.1:8443 ",
		"WINDREX_RELAY_DATA_DIR": " /var/lib/windrex-relay ",
		"WINDREX_RELAY_HOSTS":    " relay.example.com,203.0.113.10 ",
		"WINDREX_RELAY_CERT":     " /etc/ssl/relay/fullchain.pem ",
		"WINDREX_RELAY_KEY":      " /etc/ssl/relay/privkey.pem ",
		"WINDREX_RELAY_SECRET":   "test-relay-secret",
		"WINDREX_RELAY_HTTP":     "yes",
	}
	cfg, err := parseConfig(nil, "/home/alice/.config/windrex-relay", mapGetenv(env), &bytes.Buffer{})
	if err != nil {
		t.Fatalf("parseConfig(env) error: %v", err)
	}
	want := relayConfig{
		listen:    "127.0.0.1:8443",
		dataDir:   "/var/lib/windrex-relay",
		certFile:  "/etc/ssl/relay/fullchain.pem",
		keyFile:   "/etc/ssl/relay/privkey.pem",
		hosts:     "relay.example.com,203.0.113.10",
		secret:    "test-relay-secret",
		plainHTTP: true,
	}
	if cfg != want {
		t.Fatalf("env config = %+v, want %+v", cfg, want)
	}
}

func TestParseConfigFlagPrecedenceOverEnv(t *testing.T) {
	env := map[string]string{
		"WINDREX_RELAY_LISTEN":   ":8443",
		"WINDREX_RELAY_DATA_DIR": "/var/lib/windrex-relay",
		"WINDREX_RELAY_HOSTS":    "relay.example.com",
		"WINDREX_RELAY_CERT":     "/etc/ssl/env-cert.pem",
		"WINDREX_RELAY_KEY":      "/etc/ssl/env-key.pem",
		"WINDREX_RELAY_SECRET":   "env-secret",
		"WINDREX_RELAY_HTTP":     "1",
	}
	args := []string{
		"-listen", ":9443",
		"-data-dir", "/srv/windrex-relay",
		"-hosts", "203.0.113.10",
		"-cert", "/etc/ssl/cli-cert.pem",
		"-key", "/etc/ssl/cli-key.pem",
		"-secret", "cli-secret",
		"-http=false",
	}
	cfg, err := parseConfig(args, "/home/alice/.config/windrex-relay", mapGetenv(env), &bytes.Buffer{})
	if err != nil {
		t.Fatalf("parseConfig(flags over env) error: %v", err)
	}
	want := relayConfig{
		listen:    ":9443",
		dataDir:   "/srv/windrex-relay",
		certFile:  "/etc/ssl/cli-cert.pem",
		keyFile:   "/etc/ssl/cli-key.pem",
		hosts:     "203.0.113.10",
		secret:    "cli-secret",
		plainHTTP: false,
	}
	if cfg != want {
		t.Fatalf("flags over env = %+v, want %+v", cfg, want)
	}

	// Explicit -http enables plain HTTP even when WINDREX_RELAY_HTTP=false,
	// and explicit empty string flags clear env defaults.
	cfg, err = parseConfig(
		[]string{"-http", "-secret", "", "-hosts", ""},
		"/home/alice/.config/windrex-relay",
		mapGetenv(map[string]string{
			"WINDREX_RELAY_HTTP":   "false",
			"WINDREX_RELAY_SECRET": "env-secret",
			"WINDREX_RELAY_HOSTS":  "relay.example.com",
		}),
		&bytes.Buffer{},
	)
	if err != nil {
		t.Fatalf("parseConfig(-http override) error: %v", err)
	}
	if !cfg.plainHTTP || cfg.secret != "" || cfg.hosts != "" {
		t.Fatalf("expected -http=true and cleared secret/hosts, got %+v", cfg)
	}
}

func TestParseConfigHelpAndInvalidFlag(t *testing.T) {
	var helpOut bytes.Buffer
	_, err := parseConfig([]string{"-h"}, "/home/alice/.config/windrex-relay", nil, &helpOut)
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("parseConfig(-h) err = %v, want flag.ErrHelp", err)
	}
	help := helpOut.String()
	for _, envVar := range []string{
		"WINDREX_RELAY_LISTEN",
		"WINDREX_RELAY_DATA_DIR",
		"WINDREX_RELAY_HOSTS",
		"WINDREX_RELAY_CERT",
		"WINDREX_RELAY_KEY",
		"WINDREX_RELAY_SECRET",
		"WINDREX_RELAY_HTTP",
	} {
		if !strings.Contains(help, envVar) {
			t.Errorf("help text missing %s:\n%s", envVar, help)
		}
	}

	var errOut bytes.Buffer
	if _, err := parseConfig([]string{"-unknown-flag"}, "/home/alice/.config/windrex-relay", nil, &errOut); err == nil {
		t.Fatalf("expected error for unknown flag")
	}
}

func TestFormatStartupInfo(t *testing.T) {
	withSecret := formatStartupInfo("https", "0.0.0.0:7443", ":7443", "abc123pin", false, true)
	if !strings.Contains(withSecret, "windrex-relay listening on https://0.0.0.0:7443") {
		t.Fatalf("missing listen line: %q", withSecret)
	}
	if !strings.Contains(withSecret, "host discovery: enabled at GET /api/hosts") {
		t.Fatalf("missing enabled discovery note: %q", withSecret)
	}
	if !strings.Contains(withSecret, "self-signed TLS cert pin: abc123pin") {
		t.Fatalf("missing pin line: %q", withSecret)
	}
	if !strings.Contains(withSecret, "--url https://<your-public-host-or-ip>:7443 --pin abc123pin --secret <secret> --name <host-name> --trust-relay") {
		t.Fatalf("missing fleet flags in connect hint: %q", withSecret)
	}
	if !strings.Contains(withSecret, "https://<your-public-host-or-ip>:7443/#r=<secret>&p=abc123pin") {
		t.Fatalf("missing fleet URL template: %q", withSecret)
	}

	withoutSecret := formatStartupInfo("https", "0.0.0.0:7443", ":7443", "abc123pin", false, false)
	if !strings.Contains(withoutSecret, "host discovery: disabled") {
		t.Fatalf("missing disabled discovery note: %q", withoutSecret)
	}
	if !strings.Contains(withoutSecret, "self-signed TLS cert pin: abc123pin") {
		t.Fatalf("missing pin line when secret unset: %q", withoutSecret)
	}
	if strings.Contains(withoutSecret, "--secret") || strings.Contains(withoutSecret, "#r=") {
		t.Fatalf("unexpected secret/fleet hint when secret is unset: %q", withoutSecret)
	}

	on443 := formatStartupInfo("https", "[::]:443", ":443", "abc123pin", false, true)
	if strings.Contains(on443, ":443/#r=") || strings.Contains(on443, ":443 --pin") {
		t.Fatalf("expected :443 port to be omitted in URLs: %q", on443)
	}
	if !strings.Contains(on443, "https://<your-public-host-or-ip>/#r=<secret>&p=abc123pin") {
		t.Fatalf("missing port-443 fleet URL template: %q", on443)
	}

	customCert := formatStartupInfo("https", "0.0.0.0:7443", ":7443", "abc123pin", true, true)
	if strings.Contains(customCert, "self-signed TLS cert pin") || strings.Contains(customCert, "--pin") {
		t.Fatalf("unexpected self-signed pin hint for custom cert: %q", customCert)
	}

	plainHTTP := formatStartupInfo("http", "127.0.0.1:7443", "127.0.0.1:7443", "", false, true)
	if !strings.Contains(plainHTTP, "windrex-relay listening on http://127.0.0.1:7443") {
		t.Fatalf("missing plain HTTP listen line: %q", plainHTTP)
	}
	if !strings.Contains(plainHTTP, "host discovery: enabled at GET /api/hosts") {
		t.Fatalf("missing enabled discovery note for plain HTTP: %q", plainHTTP)
	}
	if strings.Contains(plainHTTP, "self-signed TLS cert pin") {
		t.Fatalf("unexpected pin hint in plain HTTP mode: %q", plainHTTP)
	}
}

package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"gorex/internal/directrelay"
)

type relayConfig struct {
	listen    string
	dataDir   string
	certFile  string
	keyFile   string
	hosts     string
	secret    string
	plainHTTP bool
}

func defaultDataDir() string {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".config", "windrex-relay")
	}
	return "."
}

func envOr(getenv func(string) string, key, fallback string) string {
	if v := strings.TrimSpace(getenv(key)); v != "" {
		return v
	}
	return fallback
}

func parseEnvBool(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes":
		return true
	default:
		return false
	}
}

func parseConfig(args []string, defaultDir string, getenv func(string) string, stderr io.Writer) (relayConfig, error) {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	fs := flag.NewFlagSet("windrex-relay", flag.ContinueOnError)
	if stderr != nil {
		fs.SetOutput(stderr)
	}

	var cfg relayConfig
	fs.StringVar(&cfg.listen, "listen", envOr(getenv, "WINDREX_RELAY_LISTEN", ":7443"), "address to listen on, e.g. :7443 or :443 (env: WINDREX_RELAY_LISTEN)")
	fs.StringVar(&cfg.dataDir, "data-dir", envOr(getenv, "WINDREX_RELAY_DATA_DIR", defaultDir), "directory for auto-generated TLS certificate (env: WINDREX_RELAY_DATA_DIR)")
	fs.StringVar(&cfg.certFile, "cert", strings.TrimSpace(getenv("WINDREX_RELAY_CERT")), "optional PEM certificate file; auto-generates self-signed cert when empty (env: WINDREX_RELAY_CERT)")
	fs.StringVar(&cfg.keyFile, "key", strings.TrimSpace(getenv("WINDREX_RELAY_KEY")), "optional PEM private key file (env: WINDREX_RELAY_KEY)")
	fs.StringVar(&cfg.hosts, "hosts", strings.TrimSpace(getenv("WINDREX_RELAY_HOSTS")), "comma-separated public IP or DNS names to embed in self-signed cert SANs (env: WINDREX_RELAY_HOSTS)")
	fs.StringVar(&cfg.secret, "secret", getenv("WINDREX_RELAY_SECRET"), "optional shared secret (relay token) required for host registration and GET /api/hosts discovery; disabled when empty (env: WINDREX_RELAY_SECRET)")
	fs.BoolVar(&cfg.plainHTTP, "http", parseEnvBool(getenv("WINDREX_RELAY_HTTP")), "serve plain HTTP; only when running behind a TLS-terminating reverse proxy (env: WINDREX_RELAY_HTTP)")

	if err := fs.Parse(args); err != nil {
		return relayConfig{}, err
	}
	return cfg, nil
}

func main() {
	cfg, err := parseConfig(os.Args[1:], defaultDataDir(), os.Getenv, os.Stderr)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			os.Exit(0)
		}
		os.Exit(2)
	}

	srv := directrelay.NewServer(cfg.secret, log.Printf)
	httpSrv := &http.Server{
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	ln, err := net.Listen("tcp", cfg.listen)
	if err != nil {
		log.Fatalf("windrex-relay: listen %s: %v", cfg.listen, err)
	}

	var pin string
	scheme := "https"
	if cfg.plainHTTP {
		scheme = "http"
	} else {
		var cert tls.Certificate
		if cfg.certFile != "" || cfg.keyFile != "" {
			cert, pin, err = directrelay.LoadCertPair(cfg.certFile, cfg.keyFile)
			if err != nil {
				log.Fatalf("windrex-relay: load cert: %v", err)
			}
		} else {
			var san []string
			for _, h := range strings.Split(cfg.hosts, ",") {
				if h = strings.TrimSpace(h); h != "" {
					san = append(san, h)
				}
			}
			cert, pin, err = directrelay.LoadOrCreateCert(cfg.dataDir, "relay", san)
			if err != nil {
				log.Fatalf("windrex-relay: create cert: %v", err)
			}
		}
		ln = tls.NewListener(ln, &tls.Config{
			MinVersion:   tls.VersionTLS12,
			Certificates: []tls.Certificate{cert},
		})
	}

	_, _ = fmt.Fprint(os.Stdout, formatStartupInfo(scheme, ln.Addr().String(), cfg.listen, pin, cfg.certFile != "", cfg.secret != ""))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		srv.Close()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(sctx)
	}()

	if err := httpSrv.Serve(ln); err != nil && err != http.ErrServerClosed {
		log.Fatalf("windrex-relay: serve: %v", err)
	}
}

func formatStartupInfo(scheme, addr, listen, pin string, customCert, hasSecret bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "windrex-relay listening on %s://%s\n", scheme, addr)
	if hasSecret {
		b.WriteString("host discovery: enabled at GET /api/hosts (requires Authorization: Bearer <secret>)\n")
	} else {
		b.WriteString("host discovery: disabled (set -secret or WINDREX_RELAY_SECRET to enable GET /api/hosts)\n")
	}
	if pin != "" && !customCert {
		fmt.Fprintf(&b, "self-signed TLS cert pin: %s\n", pin)
		b.WriteString("connect a host with:\n")
		fmt.Fprintf(&b, "  gorex rexapi direct relay --url https://<your-public-host-or-ip>%s --pin %s", portSuffix(listen), pin)
		if hasSecret {
			b.WriteString(" --secret <secret> --name <host-name> --trust-relay")
		}
		b.WriteByte('\n')
		if hasSecret {
			fmt.Fprintf(&b, "fleet discovery URL template:\n  https://<your-public-host-or-ip>%s/#r=<secret>&p=%s\n", portSuffix(listen), pin)
		}
	}
	return b.String()
}

func portSuffix(listen string) string {
	_, port, err := net.SplitHostPort(listen)
	if err != nil || port == "" || port == "443" {
		return ""
	}
	return ":" + port
}

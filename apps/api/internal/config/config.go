// Package config loads API/worker configuration from environment variables.
// Secrets (DB/Redis passwords) come from the environment file written by the
// installer (mode 0600); the master key is read from its own file.
package config

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/validate"
)

// Config is the full runtime configuration.
type Config struct {
	ListenAddr      string        // ORBIO_LISTEN_ADDR, default 127.0.0.1:8081
	PublicURL       *url.URL      // ORBIO_PUBLIC_URL, e.g. https://panel.example.com (the only allowed Origin)
	DatabaseURL     string        // ORBIO_DATABASE_URL (orbio_app role)
	MigrateURL      string        // ORBIO_MIGRATE_DATABASE_URL (orbio_migrate role), only for `migrate`
	RedisURL        string        // ORBIO_REDIS_URL
	MasterKeyFile   string        // ORBIO_MASTER_KEY_FILE, default /etc/orbiopanel/master.key
	AgentSocket     string        // ORBIO_AGENT_SOCKET, default /run/orbiopanel/agent.sock
	SessionIdle     time.Duration // ORBIO_SESSION_IDLE, default 30m
	SessionAbsolute time.Duration // ORBIO_SESSION_ABSOLUTE, default 12h
	SMTPAddr        string        // ORBIO_SMTP_ADDR host:port
	SMTPUsername    string        // ORBIO_SMTP_USERNAME
	SMTPPassword    string        // ORBIO_SMTP_PASSWORD
	SMTPFrom        string        // ORBIO_SMTP_FROM
	SMTPRequireTLS  bool          // ORBIO_SMTP_REQUIRE_TLS, default true
	ArgonParallel   int           // ORBIO_ARGON_MAX_CONCURRENT, default 4 (bounds memory: 64 MiB each)
	DevMode         bool          // ORBIO_DEV, relaxes nothing security-related; enables human-readable logs
	// ServerIPs are this server's public addresses (ORBIO_SERVER_IPS, comma
	// separated), which customers' DNS records must point to. Empty: the DNS
	// check shows what it finds without judging it.
	ServerIPs []netip.Addr
	// DNSResolver, if set, is the DNS server (host:port) the DNS check asks
	// instead of the system resolver (ORBIO_DNS_RESOLVER).
	DNSResolver string
	// EdgeTLSAddr is where the worker reaches Caddy's HTTPS listener to see
	// which certificate it serves (ORBIO_EDGE_TLS_ADDR, default 127.0.0.1:443).
	EdgeTLSAddr string
	// PDNSURL is PowerDNS's HTTP API (ORBIO_PDNS_URL, e.g.
	// http://127.0.0.1:8082); empty turns DNS hosting off. Its key is read
	// from ORBIO_PDNS_API_KEY_FILE. DNSNameservers are the name servers
	// zones are delegated to (ORBIO_DNS_NAMESERVERS, comma separated).
	PDNSURL        string
	PDNSAPIKey     string
	DNSNameservers []string
	// MailHostname is the mail server's public name (ORBIO_MAIL_HOSTNAME,
	// e.g. mail.example.com), which mail domains' MX records point to and
	// mail programs connect to. Empty turns mail off.
	MailHostname string
	// WebmailURL is where mailbox users read mail in the browser
	// (ORBIO_WEBMAIL_URL, e.g. https://mail.example.com/). Empty: no webmail.
	WebmailURL string
}

// Resolver returns the resolver for DNS checks.
func (c *Config) Resolver() *net.Resolver {
	if c.DNSResolver == "" {
		return net.DefaultResolver
	}
	addr := c.DNSResolver
	return &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, network, addr)
	}}
}

func env(key, def string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return def
}

// Load reads and validates configuration. needDB/needRedis let subcommands
// such as `openapi` run without infrastructure.
func Load() (*Config, error) {
	c := &Config{
		ListenAddr:    env("ORBIO_LISTEN_ADDR", "127.0.0.1:8081"),
		DatabaseURL:   os.Getenv("ORBIO_DATABASE_URL"),
		MigrateURL:    os.Getenv("ORBIO_MIGRATE_DATABASE_URL"),
		RedisURL:      os.Getenv("ORBIO_REDIS_URL"),
		MasterKeyFile: env("ORBIO_MASTER_KEY_FILE", "/etc/orbiopanel/master.key"),
		AgentSocket:   env("ORBIO_AGENT_SOCKET", "/run/orbiopanel/agent.sock"),
		SMTPAddr:      os.Getenv("ORBIO_SMTP_ADDR"),
		SMTPUsername:  os.Getenv("ORBIO_SMTP_USERNAME"),
		SMTPPassword:  os.Getenv("ORBIO_SMTP_PASSWORD"),
		SMTPFrom:      env("ORBIO_SMTP_FROM", "Orbiopanel <no-reply@localhost>"),
	}
	var errs []error
	var err error

	pub := env("ORBIO_PUBLIC_URL", "http://localhost:8080")
	c.PublicURL, err = url.Parse(pub)
	if err != nil || c.PublicURL.Host == "" || (c.PublicURL.Scheme != "https" && c.PublicURL.Scheme != "http") ||
		c.PublicURL.Path != "" && c.PublicURL.Path != "/" || c.PublicURL.RawQuery != "" {
		errs = append(errs, fmt.Errorf("ORBIO_PUBLIC_URL must be an origin like https://panel.example.com, got %q", pub))
	} else {
		c.PublicURL.Path = ""
		if c.PublicURL.Scheme == "http" && c.PublicURL.Hostname() != "localhost" {
			errs = append(errs, errors.New("ORBIO_PUBLIC_URL must use https (plain http is allowed only for localhost)"))
		}
	}

	if c.SessionIdle, err = time.ParseDuration(env("ORBIO_SESSION_IDLE", "30m")); err != nil || c.SessionIdle < time.Minute || c.SessionIdle > 24*time.Hour {
		errs = append(errs, errors.New("ORBIO_SESSION_IDLE must be between 1m and 24h"))
	}
	if c.SessionAbsolute, err = time.ParseDuration(env("ORBIO_SESSION_ABSOLUTE", "12h")); err != nil || c.SessionAbsolute < c.SessionIdle || c.SessionAbsolute > 30*24*time.Hour {
		errs = append(errs, errors.New("ORBIO_SESSION_ABSOLUTE must be >= idle and <= 720h"))
	}
	if c.SMTPRequireTLS, err = strconv.ParseBool(env("ORBIO_SMTP_REQUIRE_TLS", "true")); err != nil {
		errs = append(errs, errors.New("ORBIO_SMTP_REQUIRE_TLS must be true/false"))
	}
	if c.ArgonParallel, err = strconv.Atoi(env("ORBIO_ARGON_MAX_CONCURRENT", "4")); err != nil || c.ArgonParallel < 1 || c.ArgonParallel > 64 {
		errs = append(errs, errors.New("ORBIO_ARGON_MAX_CONCURRENT must be 1..64"))
	}
	c.DevMode = strings.EqualFold(os.Getenv("ORBIO_DEV"), "true")
	for s := range strings.SplitSeq(os.Getenv("ORBIO_SERVER_IPS"), ",") {
		if s = strings.TrimSpace(s); s == "" {
			continue
		}
		a, err := netip.ParseAddr(s)
		if err != nil || a.Zone() != "" || a.IsUnspecified() || a.IsMulticast() {
			errs = append(errs, fmt.Errorf("ORBIO_SERVER_IPS: %q is not a unicast IP address", s))
			continue
		}
		if a = a.Unmap(); !slices.Contains(c.ServerIPs, a) {
			c.ServerIPs = append(c.ServerIPs, a)
		}
	}
	if len(c.ServerIPs) > 16 {
		errs = append(errs, errors.New("ORBIO_SERVER_IPS: at most 16 addresses"))
	}
	for _, v := range []struct{ name, val string }{
		{"ORBIO_DNS_RESOLVER", os.Getenv("ORBIO_DNS_RESOLVER")},
		{"ORBIO_EDGE_TLS_ADDR", env("ORBIO_EDGE_TLS_ADDR", "127.0.0.1:443")},
	} {
		if v.val == "" {
			continue
		}
		if ap, err := netip.ParseAddrPort(v.val); err != nil || ap.Port() == 0 {
			errs = append(errs, fmt.Errorf("%s must be an IP address and port such as 127.0.0.1:53, got %q", v.name, v.val))
		}
	}
	c.DNSResolver = os.Getenv("ORBIO_DNS_RESOLVER")
	if c.PDNSURL = os.Getenv("ORBIO_PDNS_URL"); c.PDNSURL != "" {
		for n := range strings.SplitSeq(os.Getenv("ORBIO_DNS_NAMESERVERS"), ",") {
			if n = strings.TrimSpace(n); n != "" {
				c.DNSNameservers = append(c.DNSNameservers, n)
			}
		}
		if len(c.DNSNameservers) == 0 || len(c.DNSNameservers) > 8 {
			errs = append(errs, errors.New("ORBIO_DNS_NAMESERVERS: one to eight name servers when ORBIO_PDNS_URL is set"))
		}
		if b, err := os.ReadFile(env("ORBIO_PDNS_API_KEY_FILE", "/etc/orbiopanel/pdns-api.key")); err != nil {
			errs = append(errs, fmt.Errorf("ORBIO_PDNS_API_KEY_FILE: %w", err))
		} else {
			c.PDNSAPIKey = strings.TrimSpace(string(b))
		}
	}
	if h := os.Getenv("ORBIO_MAIL_HOSTNAME"); h != "" {
		n, err := validate.Domain(h)
		if err != nil {
			errs = append(errs, fmt.Errorf("ORBIO_MAIL_HOSTNAME: %q is not a host name", h))
		}
		c.MailHostname = n
	}
	if w := os.Getenv("ORBIO_WEBMAIL_URL"); w != "" {
		u, err := url.Parse(w)
		if err != nil || u.Host == "" || u.User != nil || (u.Scheme != "https" && (u.Scheme != "http" || u.Hostname() != "localhost")) || u.RawQuery != "" || u.Fragment != "" {
			errs = append(errs, fmt.Errorf("ORBIO_WEBMAIL_URL: %q is not an https:// address", w))
		}
		c.WebmailURL = w
	}
	c.EdgeTLSAddr = env("ORBIO_EDGE_TLS_ADDR", "127.0.0.1:443")
	return c, errors.Join(errs...)
}

// RequireRuntime checks the settings needed by `serve` and `worker`.
func (c *Config) RequireRuntime() error {
	var errs []error
	if c.DatabaseURL == "" {
		errs = append(errs, errors.New("ORBIO_DATABASE_URL is required"))
	}
	if c.RedisURL == "" {
		errs = append(errs, errors.New("ORBIO_REDIS_URL is required"))
	}
	return errors.Join(errs...)
}

// Origin returns the canonical origin string, e.g. "https://panel.example.com".
func (c *Config) Origin() string { return c.PublicURL.Scheme + "://" + c.PublicURL.Host }

// Command devproxy is the development stand-in for Caddy: one origin
// (http://localhost:8080) in front of the Go API and the Next.js server, so
// cookies, CSRF Origin checks and WebSockets behave exactly as in production.
//
//	/api/*, /ws/*  -> ORBIO_API_UPSTREAM  (default http://127.0.0.1:8081)
//	everything else -> ORBIO_WEB_UPSTREAM (default http://127.0.0.1:3000)
//
// It listens on loopback only and refuses to start on any other address.
// It is not shipped: production uses Caddy (deploy/caddy/Caddyfile).
package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

func main() {
	listen := flag.String("listen", "127.0.0.1:8080", "loopback address to listen on")
	apiUp := flag.String("api", env("ORBIO_API_UPSTREAM", "http://127.0.0.1:8081"), "API upstream")
	webUp := flag.String("web", env("ORBIO_WEB_UPSTREAM", "http://127.0.0.1:3000"), "Next.js upstream")
	flag.Parse()
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))

	if err := run(*listen, *apiUp, *webUp, log); err != nil {
		log.Error("devproxy", "err", err)
		os.Exit(1)
	}
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func run(listen, apiUp, webUp string, log *slog.Logger) error {
	host, _, err := net.SplitHostPort(listen)
	if err != nil {
		return err
	}
	if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return errors.New("devproxy only listens on loopback")
	}
	h, err := newHandler(apiUp, webUp, log)
	if err != nil {
		return err
	}
	srv := &http.Server{Addr: listen, Handler: h, ReadHeaderTimeout: 10 * time.Second}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
	}()
	log.Info("devproxy listening", "addr", "http://"+listen, "api", apiUp, "web", webUp)
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func newHandler(apiUp, webUp string, log *slog.Logger) (http.Handler, error) {
	api, err := proxyTo(apiUp, log)
	if err != nil {
		return nil, err
	}
	web, err := proxyTo(webUp, log)
	if err != nil {
		return nil, err
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/ws/") {
			api.ServeHTTP(w, r)
			return
		}
		web.ServeHTTP(w, r)
	}), nil
}

func proxyTo(raw string, log *slog.Logger) (*httputil.ReverseProxy, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return nil, errors.New("bad upstream URL: " + raw)
	}
	return &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(u)
			pr.Out.Host = pr.In.Host // keep the public Host, as Caddy does
			// Replace (never append to) anything the client sent: the API
			// trusts the rightmost X-Forwarded-For entry from loopback.
			pr.Out.Header.Del("X-Forwarded-For")
			pr.SetXForwarded()
		},
		ErrorLog: slog.NewLogLogger(log.Handler(), slog.LevelWarn),
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			log.Warn("upstream unavailable", "path", r.URL.Path, "err", err)
			http.Error(w, "upstream unavailable (is `make dev` running?)", http.StatusBadGateway)
		},
	}, nil
}

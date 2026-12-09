package main

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRoutingAndForwardedFor(t *testing.T) {
	var gotXFF, gotHost string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotXFF, gotHost = r.Header.Get("X-Forwarded-For"), r.Host
		_, _ = io.WriteString(w, "api")
	}))
	defer api.Close()
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "web")
	}))
	defer web.Close()

	h, err := newHandler(api.URL, web.URL, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{"/api/v1/healthz": "api", "/ws/v1/jobs/x": "api", "/login": "web", "/apix": "web", "/": "web"} {
		req := httptest.NewRequest("GET", path, nil)
		req.RemoteAddr = "192.0.2.7:5555"
		req.Host = "localhost:8080"
		req.Header.Set("X-Forwarded-For", "6.6.6.6") // spoof attempt
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Body.String() != want {
			t.Errorf("%s routed to %q, want %q", path, rr.Body.String(), want)
		}
		if want == "api" && (gotXFF != "192.0.2.7" || gotHost != "localhost:8080") {
			t.Errorf("%s: XFF=%q Host=%q; want the real client and the public host", path, gotXFF, gotHost)
		}
	}
}

func TestRefusesNonLoopback(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	for _, addr := range []string{"0.0.0.0:8080", ":8080", "192.0.2.1:8080"} {
		if err := run(addr, "http://127.0.0.1:1", "http://127.0.0.1:2", log); err == nil {
			t.Errorf("%s: expected refusal", addr)
		}
	}
}

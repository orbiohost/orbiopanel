// Package pdnstest is a tiny in-memory PowerDNS HTTP API for tests: zones
// with RRsets; create, read, patch, delete, and DNSSEC on or off with keys.
package pdnstest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/pdns"
)

// Key is the API key the fake accepts.
const Key = "test-key"

// Fake holds the zones; Fail makes every call answer 500.
type Fake struct {
	mu     sync.Mutex
	zones  map[string][]pdns.RRSet
	signed map[string]bool
	Fail   bool
}

// Start serves a Fake until the test ends; it returns it and its URL.
func Start(t testing.TB) (*Fake, string) {
	f := &Fake{zones: map[string][]pdns.RRSet{}, signed: map[string]bool{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return f, srv.URL
}

// Zone returns a zone's RRsets by "name/TYPE"; nil if there is no zone.
func (f *Fake) Zone(name string) map[string]pdns.RRSet {
	f.mu.Lock()
	defer f.mu.Unlock()
	sets, ok := f.zones[strings.TrimSuffix(name, ".")+"."]
	if !ok {
		return nil
	}
	out := map[string]pdns.RRSet{}
	for _, s := range sets {
		out[s.Name+"/"+s.Type] = s
	}
	return out
}

// Signed says whether a zone is signed (DNSSEC).
func (f *Fake) Signed(name string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.signed[strings.TrimSuffix(name, ".")+"."]
}

// SetFail turns failures on or off.
func (f *Fake) SetFail(v bool) {
	f.mu.Lock()
	f.Fail = v
	f.mu.Unlock()
}

func (f *Fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Header.Get("X-API-Key") != Key {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if f.Fail {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	const pre = "/api/v1/servers/localhost/zones"
	switch {
	case r.Method == http.MethodPost && r.URL.Path == pre:
		var z struct {
			Name string `json:"name"`
		}
		_ = json.NewDecoder(r.Body).Decode(&z)
		if _, ok := f.zones[z.Name]; ok {
			w.WriteHeader(http.StatusConflict)
			return
		}
		f.zones[z.Name] = []pdns.RRSet{{Name: z.Name, Type: "SOA"}}
		w.WriteHeader(http.StatusCreated)
	case strings.HasPrefix(r.URL.Path, pre+"/"):
		name, sub, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, pre+"/"), "/")
		sets, ok := f.zones[name]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if sub == "cryptokeys" && r.Method == http.MethodGet {
			keys := []map[string]any{}
			if f.signed[name] {
				keys = append(keys, map[string]any{
					"keytype": "csk", "active": true, "dnskey": "257 3 13 dGVzdA==",
					"ds": []string{"1234 13 2 " + strings.Repeat("ab", 32), "1234 13 4 " + strings.Repeat("cd", 48)},
				})
			}
			_ = json.NewEncoder(w).Encode(keys)
			return
		} else if sub != "" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		switch r.Method {
		case http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{"rrsets": sets, "dnssec": f.signed[name]})
		case http.MethodPut:
			var z struct {
				DNSSEC *bool `json:"dnssec"`
			}
			_ = json.NewDecoder(r.Body).Decode(&z)
			if z.DNSSEC != nil {
				f.signed[name] = *z.DNSSEC
			}
			w.WriteHeader(http.StatusNoContent)
		case http.MethodDelete:
			delete(f.zones, name)
			delete(f.signed, name)
			w.WriteHeader(http.StatusNoContent)
		case http.MethodPatch:
			var p struct {
				RRSets []pdns.RRSet `json:"rrsets"`
			}
			_ = json.NewDecoder(r.Body).Decode(&p)
			for _, c := range p.RRSets {
				out := sets[:0:0]
				for _, s := range sets {
					if s.Name != c.Name || s.Type != c.Type {
						out = append(out, s)
					}
				}
				if c.ChangeType == "REPLACE" {
					c.ChangeType = ""
					out = append(out, c)
				}
				sets = out
			}
			f.zones[name] = sets
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

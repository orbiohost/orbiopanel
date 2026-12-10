// Package pdns talks to PowerDNS Authoritative's HTTP API (PLAN P3-D1). The
// panel's database is the source of truth; Sync makes PowerDNS hold exactly
// a zone's records, so it is idempotent and repairs drift.
package pdns

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// ErrUnavailable means PowerDNS did not answer or refused the change.
var ErrUnavailable = errors.New("dns_unavailable")

// Client is a PowerDNS API client for one server ("localhost").
type Client struct {
	base   string // e.g. http://127.0.0.1:8082/api/v1/servers/localhost
	key    string
	http   *http.Client
	NS     []string // the zones' name servers, fully qualified with a dot
	SOAMbx string   // hostmaster mailbox in SOA form (hostmaster.example.com.)
}

// New returns a client. nameservers are host names (ns1.example.com).
func New(baseURL, apiKey string, nameservers []string) (*Client, error) {
	u, err := url.Parse(baseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("pdns: bad URL %q", baseURL)
	}
	if apiKey == "" || len(nameservers) == 0 {
		return nil, errors.New("pdns: an API key and at least one name server are needed")
	}
	c := &Client{
		base: strings.TrimSuffix(u.String(), "/") + "/api/v1/servers/localhost",
		key:  apiKey,
		http: &http.Client{Timeout: 10 * time.Second},
	}
	for _, n := range nameservers {
		c.NS = append(c.NS, strings.TrimSuffix(strings.ToLower(n), ".")+".")
	}
	_, parent, _ := strings.Cut(strings.TrimSuffix(c.NS[0], "."), ".")
	c.SOAMbx = "hostmaster." + parent + "."
	return c, nil
}

// Record is one record of an RRset, in PowerDNS's content form.
type Record struct {
	Content  string `json:"content"`
	Disabled bool   `json:"disabled"`
}

// RRSet is a name and type with its records. Name ends with a dot.
type RRSet struct {
	Name       string   `json:"name"`
	Type       string   `json:"type"`
	TTL        int      `json:"ttl,omitempty"`
	ChangeType string   `json:"changetype,omitempty"`
	Records    []Record `json:"records"`
}

func (c *Client) do(ctx context.Context, method, path string, body, out any) (int, error) {
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, err
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, r)
	if err != nil {
		return 0, err
	}
	req.Header.Set("X-API-Key", c.key)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.http.Do(req)
	if err != nil {
		return 0, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if res.StatusCode >= 300 {
		if res.StatusCode == http.StatusNotFound {
			return res.StatusCode, nil
		}
		return res.StatusCode, fmt.Errorf("%w: %s %s: %d %s", ErrUnavailable, method, path, res.StatusCode, strings.TrimSpace(string(data[:min(len(data), 300)])))
	}
	if out != nil && len(data) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return res.StatusCode, fmt.Errorf("%w: %w", ErrUnavailable, err)
		}
	}
	return res.StatusCode, nil
}

func zoneID(zone string) string { return url.PathEscape(strings.TrimSuffix(zone, ".") + ".") }

// Sync makes the zone exist with exactly these RRsets plus its SOA and apex
// NS (made from the client's settings), signed or not as dnssec says (PLAN
// P3-D3; PowerDNS makes one ECDSA P-256 key when signing is turned on and
// drops the keys when it is turned off). rrsets must not hold SOA or apex NS.
func (c *Client) Sync(ctx context.Context, zone string, rrsets []RRSet, dnssec bool) error {
	zone = strings.TrimSuffix(strings.ToLower(zone), ".")
	apex := zone + "."
	var cur struct {
		RRSets []RRSet `json:"rrsets"`
		DNSSEC bool    `json:"dnssec"`
	}
	st, err := c.do(ctx, http.MethodGet, "/zones/"+zoneID(zone), nil, &cur)
	if err != nil {
		return err
	}
	if st == http.StatusNotFound {
		create := map[string]any{
			"name": apex, "kind": "Native", "nameservers": c.NS, "soa_edit_api": "DEFAULT",
		}
		if _, err := c.do(ctx, http.MethodPost, "/zones", create, nil); err != nil {
			return err
		}
	}
	want := map[string]bool{}
	patch := []RRSet{}
	ns := RRSet{Name: apex, Type: "NS", TTL: 3600, ChangeType: "REPLACE"}
	for _, n := range c.NS {
		ns.Records = append(ns.Records, Record{Content: n})
	}
	patch = append(patch, ns)
	want[apex+"/NS"] = true
	for _, s := range rrsets {
		s.ChangeType = "REPLACE"
		patch = append(patch, s)
		want[s.Name+"/"+s.Type] = true
	}
	for _, s := range cur.RRSets {
		if s.Type == "SOA" || want[s.Name+"/"+s.Type] {
			continue
		}
		patch = append(patch, RRSet{Name: s.Name, Type: s.Type, ChangeType: "DELETE", Records: []Record{}})
	}
	slices.SortStableFunc(patch, func(a, b RRSet) int { return strings.Compare(a.ChangeType, b.ChangeType) }) // DELETE first
	if _, err = c.do(ctx, http.MethodPatch, "/zones/"+zoneID(zone), map[string]any{"rrsets": patch}, nil); err != nil {
		return err
	}
	if cur.DNSSEC != dnssec {
		_, err = c.do(ctx, http.MethodPut, "/zones/"+zoneID(zone), map[string]any{"dnssec": dnssec}, nil)
	}
	return err
}

// Keys are what a registrar needs for a signed zone: DS records (SHA-256
// digests) and the DNSKEY records they come from, for registrars that take
// keys instead.
type Keys struct {
	DS     []string
	DNSKEY []string
}

// Keys returns a signed zone's active key-signing keys; none if unsigned.
func (c *Client) Keys(ctx context.Context, zone string) (Keys, error) {
	var keys []struct {
		KeyType string   `json:"keytype"`
		Active  bool     `json:"active"`
		DNSKEY  string   `json:"dnskey"`
		DS      []string `json:"ds"`
	}
	k := Keys{DS: []string{}, DNSKEY: []string{}}
	st, err := c.do(ctx, http.MethodGet, "/zones/"+zoneID(zone)+"/cryptokeys", nil, &keys)
	if err != nil || st == http.StatusNotFound {
		return k, err
	}
	for _, key := range keys {
		if !key.Active || (key.KeyType != "ksk" && key.KeyType != "csk") {
			continue
		}
		k.DNSKEY = append(k.DNSKEY, key.DNSKEY)
		for _, ds := range key.DS {
			if f := strings.Fields(ds); len(f) == 4 && f[2] == "2" { // digest type 2 = SHA-256
				k.DS = append(k.DS, ds)
			}
		}
	}
	return k, nil
}

// Delete removes a zone; a zone that is not there is fine.
func (c *Client) Delete(ctx context.Context, zone string) error {
	_, err := c.do(ctx, http.MethodDelete, "/zones/"+zoneID(zone), nil, nil)
	return err
}

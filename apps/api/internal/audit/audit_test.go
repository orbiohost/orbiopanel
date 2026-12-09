package audit

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestRedact(t *testing.T) {
	in := map[string]any{
		"email":        "a@b.com",
		"password":     "hunter2",
		"NewPassword":  "x",
		"totp_code":    "123456",
		"api_key":      "k",
		"nested":       map[string]any{"session_token": "t", "ok": 1},
		"list":         []any{map[string]any{"secret": "s"}, "plain"},
		"credentialId": "c",
	}
	out := Redact(in).(map[string]any)
	b, _ := json.Marshal(out)
	for _, leaked := range []string{"hunter2", `"x"`, "123456", `"k"`, `"t"`, `"s"`, `"c"`} {
		if strings.Contains(string(b), leaked) {
			t.Errorf("leaked %s in %s", leaked, b)
		}
	}
	if out["email"] != "a@b.com" || out["nested"].(map[string]any)["ok"] != 1 {
		t.Errorf("redacted too much: %s", b)
	}
}

func TestSlogRedaction(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{ReplaceAttr: SlogReplaceAttr}))
	log.Info("x", "password", "hunter2", "user", "alice", slog.Group("g", "token", "abc"))
	if strings.Contains(buf.String(), "hunter2") || strings.Contains(buf.String(), "abc") || !strings.Contains(buf.String(), "alice") {
		t.Fatalf("bad redaction: %s", buf.String())
	}
}

func TestCanonicalMetadataStableAcrossJSONB(t *testing.T) {
	// Postgres returns jsonb with its own key order and spacing; the canonical
	// form must be identical either way, and large integers must survive.
	goSide, _ := CanonicalMetadata([]byte(`{"b":1,"a":"x","n":12345678901234567890,"z":{"y":true}}`))
	pgSide, _ := CanonicalMetadata([]byte(`{"a": "x", "b": 1, "n": 12345678901234567890, "z": {"y": true}}`))
	if !bytes.Equal(goSide, pgSide) {
		t.Fatalf("%s != %s", goSide, pgSide)
	}
	if !strings.Contains(string(goSide), "12345678901234567890") {
		t.Fatalf("number changed: %s", goSide)
	}
}

func TestRowHashChain(t *testing.T) {
	at := time.Date(2026, 12, 8, 10, 0, 0, 123456000, time.UTC)
	actor := uuid.MustParse("0190f5a4-1c2b-7d3e-8f40-123456789abc")
	ip := netip.MustParseAddr("203.0.113.7")
	h1 := RowHash(genesis, at, &actor, &ip, "r1", "auth.login", "user", actor.String(), Success, []byte("{}"))
	h1b := RowHash(genesis, at, &actor, &ip, "r1", "auth.login", "user", actor.String(), Success, []byte("{}"))
	if !bytes.Equal(h1, h1b) {
		t.Fatal("hash not deterministic")
	}
	// Changing any field changes the hash.
	variants := [][]byte{
		RowHash(genesis, at.Add(time.Microsecond), &actor, &ip, "r1", "auth.login", "user", actor.String(), Success, []byte("{}")),
		RowHash(genesis, at, nil, &ip, "r1", "auth.login", "user", actor.String(), Success, []byte("{}")),
		RowHash(genesis, at, &actor, nil, "r1", "auth.login", "user", actor.String(), Success, []byte("{}")),
		RowHash(genesis, at, &actor, &ip, "r1", "auth.logout", "user", actor.String(), Success, []byte("{}")),
		RowHash(genesis, at, &actor, &ip, "r1", "auth.login", "user", actor.String(), Denied, []byte("{}")),
		RowHash(genesis, at, &actor, &ip, "r1", "auth.login", "user", actor.String(), Success, []byte(`{"a":1}`)),
		RowHash(h1, at, &actor, &ip, "r1", "auth.login", "user", actor.String(), Success, []byte("{}")),
	}
	for i, v := range variants {
		if bytes.Equal(v, h1) {
			t.Errorf("variant %d collides", i)
		}
	}
}

func FuzzRedact(f *testing.F) {
	f.Add(`{"password":"p","a":{"token":"t"}}`)
	f.Fuzz(func(t *testing.T, s string) {
		var v any
		if json.Unmarshal([]byte(s), &v) != nil {
			return
		}
		checkNoSensitive(t, Redact(v))
	})
}

func checkNoSensitive(t *testing.T, v any) {
	switch x := v.(type) {
	case map[string]any:
		for k, val := range x {
			if IsSensitiveKey(k) && val != Redacted {
				t.Fatalf("key %q not redacted", k)
			}
			checkNoSensitive(t, val)
		}
	case []any:
		for _, val := range x {
			checkNoSensitive(t, val)
		}
	}
}

package mail

import (
	"encoding/base64"
	"strings"
	"testing"
	"time"
)

func TestBuild(t *testing.T) {
	msg, err := Build("Orbiopanel <no-reply@panel.example.com>", "a@b.com", "अपना पासवर्ड", "नमस्ते", time.Unix(0, 0))
	if err != nil {
		t.Fatal(err)
	}
	s := string(msg)
	if !strings.Contains(s, "Subject: =?utf-8?b?") || !strings.Contains(s, "To: <a@b.com>") {
		t.Fatalf("headers: %s", s)
	}
	body := s[strings.Index(s, "\r\n\r\n")+4:]
	dec, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(strings.TrimSpace(body), "\r\n", ""))
	if err != nil || string(dec) != "नमस्ते" {
		t.Fatalf("body %q %v", dec, err)
	}
}

func TestBuildRejectsHeaderInjection(t *testing.T) {
	if _, err := Build("x@y.com", "a@b.com", "hi\r\nBcc: evil@x.com", "b", time.Now()); err == nil {
		t.Fatal("subject injection accepted")
	}
	if _, err := Build("x@y.com", "a@b.com\r\nBcc: evil@x.com", "s", "b", time.Now()); err == nil {
		t.Fatal("recipient injection accepted")
	}
}

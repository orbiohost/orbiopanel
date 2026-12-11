// Package mail sends transactional email over SMTP.
package mail

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"strings"
	"time"
)

// Sender delivers messages.
type Sender interface {
	Send(ctx context.Context, to, subject, body string) error
}

// SMTP is a Sender using an SMTP relay.
type SMTP struct {
	Addr       string
	Username   string
	Password   string
	From       string
	RequireTLS bool
}

var errHeader = errors.New("mail: invalid header value")

func cleanHeader(s string) (string, error) {
	if strings.ContainsAny(s, "\r\n\x00") {
		return "", errHeader
	}
	return s, nil
}

// Build renders an RFC 5322 message with a base64 UTF-8 text body.
func Build(from, to, subject, body string, now time.Time) ([]byte, error) {
	f, err := mail.ParseAddress(from)
	if err != nil {
		return nil, fmt.Errorf("mail: from: %w", err)
	}
	t, err := mail.ParseAddress(to)
	if err != nil {
		return nil, fmt.Errorf("mail: to: %w", err)
	}
	subj, err := cleanHeader(subject)
	if err != nil {
		return nil, err
	}
	idb := make([]byte, 16)
	_, _ = rand.Read(idb)
	host := "localhost"
	if _, h, ok := strings.Cut(f.Address, "@"); ok {
		host = h
	}
	var b bytes.Buffer
	fmt.Fprintf(&b, "From: %s\r\n", f.String())
	fmt.Fprintf(&b, "To: %s\r\n", t.String())
	fmt.Fprintf(&b, "Subject: %s\r\n", mime.BEncoding.Encode("utf-8", subj))
	fmt.Fprintf(&b, "Date: %s\r\n", now.Format(time.RFC1123Z))
	fmt.Fprintf(&b, "Message-ID: <%s@%s>\r\n", hex.EncodeToString(idb), host)
	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: text/plain; charset=utf-8\r\n")
	b.WriteString("Content-Transfer-Encoding: base64\r\n")
	b.WriteString("Auto-Submitted: auto-generated\r\n\r\n")
	enc := base64.StdEncoding.EncodeToString([]byte(body))
	for len(enc) > 76 {
		b.WriteString(enc[:76] + "\r\n")
		enc = enc[76:]
	}
	b.WriteString(enc + "\r\n")
	return b.Bytes(), nil
}

// Send delivers one message. STARTTLS is required unless RequireTLS is false
// (only for a local development catcher such as Mailpit).
func (s *SMTP) Send(ctx context.Context, to, subject, body string) error {
	if s.Addr == "" {
		return errors.New("mail: ORBIO_SMTP_ADDR is not configured")
	}
	msg, err := Build(s.From, to, subject, body, time.Now())
	if err != nil {
		return err
	}
	host, _, err := net.SplitHostPort(s.Addr)
	if err != nil {
		return err
	}
	d := net.Dialer{Timeout: 10 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", s.Addr)
	if err != nil {
		return err
	}
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	c, err := smtp.NewClient(conn, host)
	if err != nil {
		_ = conn.Close()
		return err
	}
	defer c.Close()
	if ok, _ := c.Extension("STARTTLS"); ok {
		if err := c.StartTLS(&tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}); err != nil {
			return err
		}
	} else if s.RequireTLS {
		return errors.New("mail: server does not offer STARTTLS")
	}
	if s.Username != "" {
		if err := c.Auth(smtp.PlainAuth("", s.Username, s.Password, host)); err != nil {
			return err
		}
	}
	from, _ := mail.ParseAddress(s.From)
	rcpt, err := mail.ParseAddress(to)
	if err != nil {
		return err
	}
	if err := c.Mail(from.Address); err != nil {
		return err
	}
	if err := c.Rcpt(rcpt.Address); err != nil {
		return err
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(msg); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return c.Quit()
}

// PasswordReset returns the subject and body for a reset email.
func PasswordReset(locale, name, link string, ttl time.Duration) (string, string) {
	mins := int(ttl.Minutes())
	if locale == "hi" {
		return "अपना Orbiopanel पासवर्ड रीसेट करें",
			fmt.Sprintf("नमस्ते %s,\n\nकिसी ने आपके Orbiopanel खाते का पासवर्ड रीसेट करने का अनुरोध किया है। नया पासवर्ड सेट करने के लिए यह लिंक खोलें (%d मिनट तक मान्य):\n\n%s\n\nअगर यह अनुरोध आपने नहीं किया है, तो इस ईमेल को अनदेखा करें। आपका पासवर्ड नहीं बदलेगा।\n", name, mins, link)
	}
	return "Reset your Orbiopanel password",
		fmt.Sprintf("Hello %s,\n\nSomeone asked to reset the password for your Orbiopanel account. Open this link to choose a new password (valid for %d minutes):\n\n%s\n\nIf you did not ask for this, ignore this email. Your password will not change.\n", name, mins, link)
}

// Invite returns the subject and body for a new user's first email.
func Invite(locale, name, email, panel, link string, ttl time.Duration) (string, string) {
	hours := int(ttl.Hours())
	if locale == "hi" {
		return "आपका Orbiopanel खाता तैयार है",
			fmt.Sprintf("नमस्ते %s,\n\nआपके लिए एक Orbiopanel खाता बनाया गया है। अपना पासवर्ड चुनने के लिए यह लिंक खोलें (%d घंटे तक मान्य):\n\n%s\n\nउसके बाद %s पर %s से साइन इन करें।\n\nअगर आपको इस ईमेल की उम्मीद नहीं थी, तो इसे अनदेखा करें।\n", name, hours, link, panel, email)
	}
	return "Your Orbiopanel account is ready",
		fmt.Sprintf("Hello %s,\n\nAn Orbiopanel account was made for you. Open this link to choose your password (valid for %d hours):\n\n%s\n\nAfter that, sign in at %s as %s.\n\nIf you did not expect this email, ignore it.\n", name, hours, link, panel, email)
}

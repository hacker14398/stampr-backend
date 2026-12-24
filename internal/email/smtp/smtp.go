// Package smtp implements email.Provider over SMTP (EMAIL_PROVIDER=smtp).
//
// It works with any SMTP relay: Amazon SES's SMTP endpoint in staging and
// production, Mailpit locally. Every send opens one connection, bounded by the
// caller's context and the configured timeout (whichever ends first), so a
// stuck relay can never hold a request or background task for longer.
package smtp

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/hacker14398/stampr-backend/internal/email"
)

// TLS modes.
const (
	// TLSStartTLS connects in plain text and upgrades with STARTTLS before
	// anything else is sent; a server that does not offer it is refused.
	// Port 587.
	TLSStartTLS = "starttls"
	// TLSImplicit speaks TLS from the first byte. Port 465.
	TLSImplicit = "tls"
	// TLSNone sends in plain text. Development only (Mailpit); config refuses
	// it elsewhere.
	TLSNone = "none"
)

// DefaultTimeout bounds one send (dial, TLS, auth, transfer) when Config
// leaves Timeout zero.
const DefaultTimeout = 10 * time.Second

// Config configures the SMTP sender.
type Config struct {
	Host     string
	Port     int
	Username string // empty: no AUTH
	Password string
	TLS      string        // TLSStartTLS (default), TLSImplicit or TLSNone
	Timeout  time.Duration // per send; DefaultTimeout when zero
	// HelloName is sent in EHLO (default "localhost").
	HelloName string
	// TLSConfig is cloned for the handshake; ServerName is always Host.
	// Tests set RootCAs here. Nil means system roots.
	TLSConfig *tls.Config
}

// Sender sends mail through one SMTP relay.
type Sender struct {
	cfg Config
}

var _ email.Provider = (*Sender)(nil)

// New validates cfg and returns a Sender.
func New(cfg Config) (*Sender, error) {
	if cfg.Host == "" {
		return nil, errors.New("smtp: host required")
	}
	if cfg.Port <= 0 || cfg.Port > 65535 {
		return nil, fmt.Errorf("smtp: invalid port %d", cfg.Port)
	}
	if cfg.TLS == "" {
		cfg.TLS = TLSStartTLS
	}
	switch cfg.TLS {
	case TLSStartTLS, TLSImplicit, TLSNone:
	default:
		return nil, fmt.Errorf("smtp: unknown TLS mode %q", cfg.TLS)
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = DefaultTimeout
	}
	if cfg.HelloName == "" {
		cfg.HelloName = "localhost"
	}
	return &Sender{cfg: cfg}, nil
}

// Send delivers msg. Errors wrap email.ErrInvalidAddress (bad from/to),
// email.ErrPermanent (5xx reply, missing STARTTLS, auth refused) or
// email.ErrTransient (network failure, timeout, 4xx reply).
func (s *Sender) Send(ctx context.Context, from, to email.Address, msg email.Message) error {
	fromAddr, err := mail.ParseAddress(string(from))
	if err != nil {
		return fmt.Errorf("%w: from: %w", email.ErrInvalidAddress, err)
	}
	toAddr, err := mail.ParseAddress(string(to))
	if err != nil {
		return fmt.Errorf("%w: to: %w", email.ErrInvalidAddress, err)
	}
	body, err := buildMessage(fromAddr, toAddr, msg, time.Now())
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(ctx, s.cfg.Timeout)
	defer cancel()
	if err := s.deliver(ctx, fromAddr.Address, toAddr.Address, body); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return fmt.Errorf("%w: smtp send to %s:%d: %w", email.ErrTransient, s.cfg.Host, s.cfg.Port, ctxErr)
		}
		// The socket deadline is the context's deadline, so the socket can
		// time out a moment before ctx.Err() reports it. Same failure.
		if errors.Is(err, os.ErrDeadlineExceeded) {
			return fmt.Errorf("%w: smtp send to %s:%d: %w: %w", email.ErrTransient, s.cfg.Host, s.cfg.Port, context.DeadlineExceeded, err)
		}
		return classify(err)
	}
	return nil
}

func (s *Sender) deliver(ctx context.Context, from, to string, body []byte) error {
	addr := net.JoinHostPort(s.cfg.Host, strconv.Itoa(s.cfg.Port))
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	// The deadline bounds every read and write; closing on cancellation ends
	// a send whose caller gave up before the deadline.
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()

	if s.cfg.TLS == TLSImplicit {
		tc := tls.Client(conn, s.tlsConfig())
		if err := tc.HandshakeContext(ctx); err != nil {
			return err
		}
		conn = tc
	}

	c, err := smtp.NewClient(conn, s.cfg.Host)
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()
	if err := c.Hello(s.cfg.HelloName); err != nil {
		return err
	}
	if s.cfg.TLS == TLSStartTLS {
		if ok, _ := c.Extension("STARTTLS"); !ok {
			return fmt.Errorf("%w: %s does not offer STARTTLS; refusing to send in plain text", email.ErrPermanent, s.cfg.Host)
		}
		if err := c.StartTLS(s.tlsConfig()); err != nil {
			return err
		}
	}
	if s.cfg.Username != "" {
		if ok, _ := c.Extension("AUTH"); !ok {
			return fmt.Errorf("%w: %s does not offer AUTH but credentials are configured", email.ErrPermanent, s.cfg.Host)
		}
		// PlainAuth refuses to send the password unless the connection is
		// TLS or the server is localhost.
		if err := c.Auth(smtp.PlainAuth("", s.cfg.Username, s.cfg.Password, s.cfg.Host)); err != nil {
			return err
		}
	}
	if err := c.Mail(from); err != nil {
		return err
	}
	if err := c.Rcpt(to); err != nil {
		return err
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(body); err != nil {
		_ = w.Close()
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return c.Quit()
}

func (s *Sender) tlsConfig() *tls.Config {
	cfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if s.cfg.TLSConfig != nil {
		cfg = s.cfg.TLSConfig.Clone()
	}
	cfg.ServerName = s.cfg.Host
	if cfg.MinVersion < tls.VersionTLS12 {
		cfg.MinVersion = tls.VersionTLS12
	}
	return cfg
}

// classify maps an SMTP or network error onto the email sentinels: a 5xx
// reply will not succeed on retry, a 4xx reply or a network error might.
func classify(err error) error {
	if errors.Is(err, email.ErrPermanent) || errors.Is(err, email.ErrTransient) {
		return err
	}
	var tpErr *textproto.Error
	if errors.As(err, &tpErr) {
		if tpErr.Code >= 500 {
			return fmt.Errorf("%w: smtp: %w", email.ErrPermanent, err)
		}
		return fmt.Errorf("%w: smtp: %w", email.ErrTransient, err)
	}
	var recErr tls.RecordHeaderError
	var certErr *tls.CertificateVerificationError
	if errors.As(err, &recErr) || errors.As(err, &certErr) {
		return fmt.Errorf("%w: smtp tls: %w", email.ErrPermanent, err)
	}
	return fmt.Errorf("%w: smtp: %w", email.ErrTransient, err)
}

// buildMessage renders a plain-text RFC 5322 message: UTF-8, quoted-printable
// body, RFC 2047 encoded subject and display names. Header values come from
// parsed addresses and an encoded subject, so they cannot carry a line break.
func buildMessage(from, to *mail.Address, msg email.Message, now time.Time) ([]byte, error) {
	if strings.ContainsAny(msg.Subject, "\r\n") {
		return nil, fmt.Errorf("%w: subject contains a line break", email.ErrPermanent)
	}
	id, err := messageID(from.Address)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	header := func(k, v string) { b.WriteString(k + ": " + v + "\r\n") }
	header("From", from.String())
	header("To", to.String())
	header("Subject", mime.QEncoding.Encode("utf-8", msg.Subject))
	header("Date", now.UTC().Format(time.RFC1123Z))
	header("Message-ID", id)
	header("MIME-Version", "1.0")
	header("Content-Type", `text/plain; charset="utf-8"`)
	header("Content-Transfer-Encoding", "quoted-printable")
	b.WriteString("\r\n")
	qp := quotedprintable.NewWriter(&b)
	if _, err := qp.Write([]byte(msg.Text)); err != nil {
		return nil, err
	}
	if err := qp.Close(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// messageID returns a unique Message-ID in the sender's domain.
func messageID(fromAddr string) (string, error) {
	var r [16]byte
	if _, err := rand.Read(r[:]); err != nil {
		return "", err
	}
	domain := "localhost"
	if _, d, ok := strings.Cut(fromAddr, "@"); ok && d != "" {
		domain = d
	}
	return "<" + hex.EncodeToString(r[:]) + "@" + domain + ">", nil
}

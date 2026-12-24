package smtp_test

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"io"
	"math/big"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hacker14398/stampr-backend/internal/email"
	"github.com/hacker14398/stampr-backend/internal/email/smtp"
)

// fakeServer is a minimal SMTP server for one connection at a time. It
// records the envelope and message, and can be told to answer a command with
// an error reply, to require STARTTLS, or to stall.
type fakeServer struct {
	ln       net.Listener
	tls      *tls.Config // non-nil: offer STARTTLS
	failOn   string      // command (e.g. "RCPT") answered with failCode
	failCode int
	stall    bool // never send the greeting

	mu       sync.Mutex
	from, to string
	data     string
	authUsed bool
	upgraded bool
}

func startServer(t *testing.T, fs *fakeServer) (host string, port int) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	fs.ln = ln
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go fs.serve(conn)
		}
	}()
	addr := ln.Addr().(*net.TCPAddr)
	return "127.0.0.1", addr.Port
}

func (fs *fakeServer) serve(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	if fs.stall {
		_, _ = io.Copy(io.Discard, conn)
		return
	}
	r := bufio.NewReader(conn)
	w := func(s string) { _, _ = io.WriteString(conn, s+"\r\n") }
	w("220 fake ESMTP")
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		cmd := strings.ToUpper(strings.SplitN(line, " ", 2)[0])
		if fs.failOn != "" && cmd == fs.failOn {
			w(strconv.Itoa(fs.failCode) + " no")
			continue
		}
		switch cmd {
		case "EHLO", "HELO":
			if fs.tls != nil && !fs.upgradedNow() {
				w("250-fake")
				w("250-STARTTLS")
				w("250 AUTH PLAIN")
			} else {
				w("250-fake")
				w("250 AUTH PLAIN")
			}
		case "STARTTLS":
			w("220 go ahead")
			tc := tls.Server(conn, fs.tls)
			if err := tc.Handshake(); err != nil {
				return
			}
			fs.mu.Lock()
			fs.upgraded = true
			fs.mu.Unlock()
			conn = tc
			r = bufio.NewReader(conn)
			w = func(s string) { _, _ = io.WriteString(conn, s+"\r\n") }
		case "AUTH":
			fs.mu.Lock()
			fs.authUsed = true
			fs.mu.Unlock()
			w("235 ok")
		case "MAIL":
			fs.mu.Lock()
			fs.from = line
			fs.mu.Unlock()
			w("250 ok")
		case "RCPT":
			fs.mu.Lock()
			fs.to = line
			fs.mu.Unlock()
			w("250 ok")
		case "DATA":
			w("354 send")
			var b strings.Builder
			for {
				l, err := r.ReadString('\n')
				if err != nil {
					return
				}
				if l == ".\r\n" {
					break
				}
				b.WriteString(l)
			}
			fs.mu.Lock()
			fs.data = b.String()
			fs.mu.Unlock()
			w("250 queued")
		case "QUIT":
			w("221 bye")
			return
		default:
			w("250 ok")
		}
	}
}

func (fs *fakeServer) upgradedNow() bool {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	return fs.upgraded
}

func newSender(t *testing.T, host string, port int, mode string, mutate ...func(*smtp.Config)) *smtp.Sender {
	t.Helper()
	cfg := smtp.Config{Host: host, Port: port, TLS: mode, Timeout: 2 * time.Second}
	for _, m := range mutate {
		m(&cfg)
	}
	s, err := smtp.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

var testMsg = email.Message{
	Subject: "Reset your password — Stampr",
	Text:    "Hi Asha,\n\nOpen this link:\n\nhttp://localhost:3000/reset/confirm?token=abc_DEF-123\n\n.leading dot line\n",
}

func TestSendPlainRecordsEnvelopeAndMessage(t *testing.T) {
	fs := &fakeServer{}
	host, port := startServer(t, fs)
	s := newSender(t, host, port, smtp.TLSNone)

	if err := s.Send(context.Background(), "Stampr <no-reply@stampr.in>", "asha@example.com", testMsg); err != nil {
		t.Fatalf("send: %v", err)
	}
	fs.mu.Lock()
	defer fs.mu.Unlock()
	if fs.from != "MAIL FROM:<no-reply@stampr.in>" || !strings.HasPrefix(fs.to, "RCPT TO:<asha@example.com>") {
		t.Fatalf("envelope %q %q", fs.from, fs.to)
	}
	msg, err := mail.ReadMessage(strings.NewReader(strings.ReplaceAll(fs.data, "\n..", "\n.")))
	if err != nil {
		t.Fatalf("parse message: %v\n%s", err, fs.data)
	}
	subject, err := new(mime.WordDecoder).DecodeHeader(msg.Header.Get("Subject"))
	if err != nil || subject != testMsg.Subject {
		t.Fatalf("subject %q (%v)", subject, err)
	}
	if msg.Header.Get("From") != `"Stampr" <no-reply@stampr.in>` || msg.Header.Get("To") != "<asha@example.com>" {
		t.Fatalf("headers %v", msg.Header)
	}
	if !strings.HasSuffix(msg.Header.Get("Message-Id"), "@stampr.in>") || msg.Header.Get("Date") == "" {
		t.Fatalf("message-id/date %v", msg.Header)
	}
	body, err := io.ReadAll(quotedprintable.NewReader(msg.Body))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.ReplaceAll(string(body), "\r\n", "\n"); got != testMsg.Text {
		t.Fatalf("body %q", got)
	}
}

func TestSendStartTLSWithAuth(t *testing.T) {
	serverTLS, roots := selfSigned(t)
	fs := &fakeServer{tls: serverTLS}
	host, port := startServer(t, fs)
	s := newSender(t, host, port, smtp.TLSStartTLS, func(c *smtp.Config) {
		c.Username, c.Password = "smtp-user", "smtp-pass"
		c.TLSConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	})
	if err := s.Send(context.Background(), "no-reply@stampr.in", "asha@example.com", testMsg); err != nil {
		t.Fatalf("send: %v", err)
	}
	fs.mu.Lock()
	defer fs.mu.Unlock()
	if !fs.upgraded || !fs.authUsed || fs.data == "" {
		t.Fatalf("upgraded %v auth %v data %d bytes", fs.upgraded, fs.authUsed, len(fs.data))
	}
}

// With TLS=starttls a server that does not offer STARTTLS is refused before
// any credential or message is sent.
func TestSendRefusesMissingStartTLS(t *testing.T) {
	fs := &fakeServer{}
	host, port := startServer(t, fs)
	s := newSender(t, host, port, smtp.TLSStartTLS, func(c *smtp.Config) { c.Username, c.Password = "u", "p" })
	err := s.Send(context.Background(), "no-reply@stampr.in", "asha@example.com", testMsg)
	if !errors.Is(err, email.ErrPermanent) {
		t.Fatalf("got %v, want ErrPermanent", err)
	}
	fs.mu.Lock()
	defer fs.mu.Unlock()
	if fs.authUsed || fs.from != "" {
		t.Fatal("credentials or envelope sent without TLS")
	}
}

func TestSendClassifiesReplies(t *testing.T) {
	for _, tc := range []struct {
		code int
		want error
	}{{550, email.ErrPermanent}, {451, email.ErrTransient}} {
		fs := &fakeServer{failOn: "RCPT", failCode: tc.code}
		host, port := startServer(t, fs)
		s := newSender(t, host, port, smtp.TLSNone)
		if err := s.Send(context.Background(), "no-reply@stampr.in", "asha@example.com", testMsg); !errors.Is(err, tc.want) {
			t.Fatalf("%d: got %v, want %v", tc.code, err, tc.want)
		}
	}
}

func TestSendTimesOut(t *testing.T) {
	fs := &fakeServer{stall: true}
	host, port := startServer(t, fs)
	s := newSender(t, host, port, smtp.TLSNone, func(c *smtp.Config) { c.Timeout = 300 * time.Millisecond })
	start := time.Now()
	err := s.Send(context.Background(), "no-reply@stampr.in", "asha@example.com", testMsg)
	if !errors.Is(err, email.ErrTransient) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %v, want transient deadline error", err)
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("timeout not honoured: %v", took)
	}
}

func TestSendHonoursCallerCancellation(t *testing.T) {
	fs := &fakeServer{stall: true}
	host, port := startServer(t, fs)
	s := newSender(t, host, port, smtp.TLSNone, func(c *smtp.Config) { c.Timeout = time.Minute })
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(200*time.Millisecond, cancel)
	start := time.Now()
	err := s.Send(ctx, "no-reply@stampr.in", "asha@example.com", testMsg)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want context.Canceled", err)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("cancellation not honoured: %v", took)
	}
}

func TestSendRejectsBadInput(t *testing.T) {
	s := newSender(t, "127.0.0.1", 1, smtp.TLSNone) // never dialled
	if err := s.Send(context.Background(), "no-reply@stampr.in", "not an address", testMsg); !errors.Is(err, email.ErrInvalidAddress) {
		t.Fatalf("bad to: %v", err)
	}
	if err := s.Send(context.Background(), "", "a@b.in", testMsg); !errors.Is(err, email.ErrInvalidAddress) {
		t.Fatalf("bad from: %v", err)
	}
	bad := email.Message{Subject: "hi\r\nBcc: victim@example.com", Text: "x"}
	if err := s.Send(context.Background(), "no-reply@stampr.in", "a@b.in", bad); !errors.Is(err, email.ErrPermanent) {
		t.Fatalf("header injection: %v", err)
	}
}

func TestNewValidates(t *testing.T) {
	for _, cfg := range []smtp.Config{
		{Port: 25},
		{Host: "x", Port: 0},
		{Host: "x", Port: 25, TLS: "ssl"},
	} {
		if _, err := smtp.New(cfg); err == nil {
			t.Errorf("config %+v accepted", cfg)
		}
	}
}

// selfSigned returns a server TLS config for 127.0.0.1 and a pool trusting it.
func selfSigned(t *testing.T) (*tls.Config, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "fake smtp"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	return &tls.Config{
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}},
		MinVersion:   tls.VersionTLS12,
	}, pool
}

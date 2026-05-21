package alert

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"net/textproto"
	"testing"
	"time"
)

func TestSMTPSenderSendSupportsImplicitTLS(t *testing.T) {
	cert := mustSelfSignedCert(t)
	pool := x509.NewCertPool()
	parsed, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		t.Fatalf("ParseCertificate returned error: %v", err)
	}
	pool.AddCert(parsed)

	listener, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{
		Certificates: []tls.Certificate{cert},
	})
	if err != nil {
		t.Fatalf("tls.Listen returned error: %v", err)
	}
	defer listener.Close()

	errCh := make(chan error, 1)
	go func() {
		for attempt := 0; attempt < 2; attempt++ {
			conn, err := listener.Accept()
			if err != nil {
				errCh <- err
				return
			}
			err = handleSMTPConn(conn)
			if err == nil {
				errCh <- nil
				return
			}
			_ = conn.Close()
		}
		errCh <- context.DeadlineExceeded
	}()

	sender := SMTPSender{
		Host:        "127.0.0.1",
		Port:        listener.Addr().(*net.TCPAddr).Port,
		From:        "noreply@example.com",
		UseTLS:      true,
		ImplicitTLS: true,
		TLSConfig: &tls.Config{
			RootCAs: pool,
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	err = sender.Send(ctx, Message{
		To:      "user@example.com",
		Subject: "subject",
		Body:    "body",
	})
	if err != nil {
		t.Fatalf("Send returned error: %v", err)
	}
	if err := <-errCh; err != nil {
		t.Fatalf("smtp server returned error: %v", err)
	}
}

func handleSMTPConn(conn net.Conn) error {
	defer conn.Close()

	tp := textproto.NewConn(conn)
	defer tp.Close()

	if err := tp.PrintfLine("220 localhost ESMTP ready"); err != nil {
		return err
	}

	for {
		line, err := tp.ReadLine()
		if err != nil {
			return err
		}

		switch {
		case hasPrefixFold(line, "EHLO "), hasPrefixFold(line, "HELO "):
			if err := tp.PrintfLine("250-localhost"); err != nil {
				return err
			}
			if err := tp.PrintfLine("250 OK"); err != nil {
				return err
			}
		case hasPrefixFold(line, "MAIL FROM:"):
			if err := tp.PrintfLine("250 OK"); err != nil {
				return err
			}
		case hasPrefixFold(line, "RCPT TO:"):
			if err := tp.PrintfLine("250 OK"); err != nil {
				return err
			}
		case hasPrefixFold(line, "DATA"):
			if err := tp.PrintfLine("354 End data with <CR><LF>.<CR><LF>"); err != nil {
				return err
			}
			for {
				bodyLine, err := tp.ReadLine()
				if err != nil {
					return err
				}
				if bodyLine == "." {
					break
				}
			}
			if err := tp.PrintfLine("250 queued"); err != nil {
				return err
			}
		case hasPrefixFold(line, "QUIT"):
			return tp.PrintfLine("221 bye")
		default:
			return tp.PrintfLine("250 OK")
		}
	}
}

func mustSelfSignedCert(t *testing.T) tls.Certificate {
	t.Helper()

	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("GenerateKey returned error: %v", err)
	}

	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject: pkix.Name{
			CommonName: "127.0.0.1",
		},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              []string{"localhost"},
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
	}

	der, err := x509.CreateCertificate(rand.Reader, template, template, &privateKey.PublicKey, privateKey)
	if err != nil {
		t.Fatalf("CreateCertificate returned error: %v", err)
	}

	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(privateKey)})

	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatalf("X509KeyPair returned error: %v", err)
	}
	return cert
}

func hasPrefixFold(s, prefix string) bool {
	if len(s) < len(prefix) {
		return false
	}
	return textproto.CanonicalMIMEHeaderKey(s[:len(prefix)]) == textproto.CanonicalMIMEHeaderKey(prefix)
}

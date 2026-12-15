// SPDX-License-Identifier: AGPL-3.0-or-later

// Package tlscert serves a certificate from files and picks up renewals
// (certbot, your own CA, a reverse proxy's CA) without a restart.
package tlscert

import (
	"crypto/tls"
	"fmt"
	"log"
	"os"
	"sync"
	"time"
)

// Loader reloads the key pair when either file changes, checking at most once a minute.
type Loader struct {
	certFile, keyFile string

	mu        sync.Mutex
	cur       *tls.Certificate
	certMod   time.Time
	keyMod    time.Time
	lastCheck time.Time
}

// New loads the key pair now, so a bad certificate fails at startup.
func New(certFile, keyFile string) (*Loader, error) {
	l := &Loader{certFile: certFile, keyFile: keyFile}
	if err := l.reload(); err != nil {
		return nil, err
	}
	return l, nil
}

func (l *Loader) reload() error {
	cs, err := os.Stat(l.certFile)
	if err != nil {
		return fmt.Errorf("TLS certificate: %w", err)
	}
	ks, err := os.Stat(l.keyFile)
	if err != nil {
		return fmt.Errorf("TLS key: %w", err)
	}
	if l.cur != nil && cs.ModTime().Equal(l.certMod) && ks.ModTime().Equal(l.keyMod) {
		return nil
	}
	c, err := tls.LoadX509KeyPair(l.certFile, l.keyFile)
	if err != nil {
		return fmt.Errorf("TLS key pair: %w", err)
	}
	l.cur, l.certMod, l.keyMod = &c, cs.ModTime(), ks.ModTime()
	return nil
}

// GetCertificate is for tls.Config.GetCertificate.
func (l *Loader) GetCertificate(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if time.Since(l.lastCheck) > time.Minute {
		l.lastCheck = time.Now()
		if err := l.reload(); err != nil {
			log.Printf("keeping the current certificate: %v", err)
		}
	}
	return l.cur, nil
}

// Config is the server's TLS configuration: TLS 1.3 only. Go's defaults
// (1.24+) prefer the hybrid post-quantum key exchange X25519MLKEM768.
func (l *Loader) Config() *tls.Config {
	return &tls.Config{
		MinVersion:     tls.VersionTLS13,
		GetCertificate: l.GetCertificate,
		NextProtos:     []string{"h2", "http/1.1"},
	}
}

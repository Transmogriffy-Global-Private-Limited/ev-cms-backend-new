// Package smtpsink is a small TLS mail server for tests. Call Trust in TestMain:
// it makes the server's certificate valid for the whole test process.
package smtpsink

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

var certificate tls.Certificate

// Trust runs the tests with the sink's certificate trusted.
func Trust(m *testing.M) int {
	dir, err := os.MkdirTemp("", "smtpsink")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(dir)
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		panic(err)
	}
	template := x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true,
		BasicConstraintsValid: true, DNSNames: []string{"localhost"}, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature}
	der, err := x509.CreateCertificate(rand.Reader, &template, &template, &key.PublicKey, key)
	if err != nil {
		panic(err)
	}
	certificate = tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
	path := filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		panic(err)
	}
	if err := os.Setenv("SSL_CERT_FILE", path); err != nil {
		panic(err)
	}
	return m.Run()
}

// Faults a sink can have.
const (
	RefuseLogin  = "login"
	RefuseSender = "sender"
	RefusePerson = "person"
	// HangUp drops the connection after the whole mail has come in.
	HangUp = "hang-up"
)

// Sink is one server.
type Sink struct {
	Port  int
	mutex sync.Mutex
	fault string
	mails []string
	// upgrade: the server starts plain and offers STARTTLS (port 587), and signs
	// people in with LOGIN instead of PLAIN.
	upgrade bool
}

// Start runs a server that is encrypted from the first byte (port 465).
func Start(t *testing.T) *Sink {
	t.Helper()
	return start(t, false)
}

// StartUpgrading runs a server that offers STARTTLS (port 587) and LOGIN.
func StartUpgrading(t *testing.T) *Sink {
	t.Helper()
	return start(t, true)
}

func start(t *testing.T, upgrade bool) *Sink {
	t.Helper()
	settings := &tls.Config{Certificates: []tls.Certificate{certificate}}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err == nil && !upgrade {
		listener = tls.NewListener(listener, settings)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	sink := &Sink{Port: listener.Addr().(*net.TCPAddr).Port, upgrade: upgrade}
	go func() {
		for {
			connection, err := listener.Accept()
			if err != nil {
				return
			}
			go sink.serve(connection)
		}
	}()
	return sink
}

// Break gives the server a fault; "" repairs it.
func (sink *Sink) Break(fault string) {
	sink.mutex.Lock()
	defer sink.mutex.Unlock()
	sink.fault = fault
}

// Mails are the received mails, sender line and recipient line first.
func (sink *Sink) Mails() []string {
	sink.mutex.Lock()
	defer sink.mutex.Unlock()
	return append([]string(nil), sink.mails...)
}

func (sink *Sink) serve(connection net.Conn) {
	defer connection.Close()
	reader := bufio.NewReader(connection)
	say := func(line string) { _, _ = connection.Write([]byte(line + "\r\n")) }
	sink.mutex.Lock()
	fault := sink.fault
	sink.mutex.Unlock()
	say("220 sink")
	mail := ""
	secured := !sink.upgrade
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		command := strings.ToUpper(line)
		switch {
		case strings.HasPrefix(command, "EHLO"):
			say("250-sink")
			say("250-8BITMIME")
			switch {
			case !secured:
				say("250 STARTTLS")
			case sink.upgrade:
				say("250 AUTH LOGIN")
			default:
				say("250 AUTH PLAIN")
			}
		case strings.HasPrefix(command, "STARTTLS"):
			say("220 go ahead")
			connection = tls.Server(connection, &tls.Config{Certificates: []tls.Certificate{certificate}})
			reader = bufio.NewReader(connection)
			secured = true
		case strings.HasPrefix(command, "AUTH LOGIN"):
			for _, prompt := range []string{"334 VXNlcm5hbWU6", "334 UGFzc3dvcmQ6"} {
				say(prompt)
				if _, err := reader.ReadString('\n'); err != nil {
					return
				}
			}
			say("235 welcome")
		case strings.HasPrefix(command, "AUTH"):
			if fault == RefuseLogin {
				say("535 wrong password")
			} else {
				say("235 welcome")
			}
		case strings.HasPrefix(command, "MAIL"):
			if fault == RefuseSender {
				say("553 not your address")
				continue
			}
			mail = line
			say("250 ok")
		case strings.HasPrefix(command, "RCPT"):
			if fault == RefusePerson {
				say("550 no such person")
				continue
			}
			mail += line
			say("250 ok")
		case strings.HasPrefix(command, "DATA"):
			say("354 go")
			for {
				text, err := reader.ReadString('\n')
				if err != nil {
					return
				}
				if text == ".\r\n" {
					break
				}
				mail += text
			}
			if fault == HangUp {
				return
			}
			sink.mutex.Lock()
			sink.mails = append(sink.mails, mail)
			sink.mutex.Unlock()
			say("250 taken")
		case strings.HasPrefix(command, "QUIT"):
			say("221 bye")
			return
		default:
			say("250 ok")
		}
	}
}

package mail

import (
	"context"
	"net"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/testsupport/smtpsink"
)

// A server that takes the connection and then says nothing, at whatever step,
// must not hold the sender longer than the send may take.
func TestSilentServerEndsWithTheSend(t *testing.T) {
	for name, server := range map[string]struct {
		ssl  bool
		says string
	}{
		"ssl, no handshake":      {true, ""},
		"no greeting":            {false, ""},
		"greeting, then nothing": {false, "220 hello\r\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			go func() {
				for {
					connection, err := listener.Accept()
					if err != nil {
						return
					}
					defer connection.Close()
					_, _ = connection.Write([]byte(server.says))
				}
			}()
			sender, err := NewSMTPSender(config.Mail{Host: "localhost", Port: listener.Addr().(*net.TCPAddr).Port, UseSSL: server.ssl, UseTLS: !server.ssl,
				Username: "u", Password: "p", FromAddress: "a@example.invalid", FromName: "x", DisplayLocation: time.UTC})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
			defer cancel()
			done := make(chan error, 1)
			go func() {
				done <- sender.SendMessage(ctx, "b@example.invalid", NotificationTemplate, MessagePayload{Title: "t", Line: "l"})
			}()
			select {
			case err := <-done:
				if err == nil || !strings.Contains(ExplainFailure(err), "did not answer in time") {
					t.Fatalf("silent server: %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the send never ended")
			}
		})
	}
}

// The real CPO connection, only with this machine allowed, signs in to both
// kinds of server: PLAIN on port-465 style TLS, and STARTTLS with LOGIN. Sends
// at the same moment do not disturb each other.
func TestCPOConnectionSignsIn(t *testing.T) {
	for name, sink := range map[string]*smtpsink.Sink{"ssl": smtpsink.Start(t), "starttls": smtpsink.StartUpgrading(t)} {
		cfg := config.Mail{Host: "localhost", Port: sink.Port, UseSSL: name == "ssl", UseTLS: name != "ssl", Username: "u", Password: "p", FromAddress: "a@example.invalid", FromName: "x", DisplayLocation: time.UTC}
		sender, err := newSender(cfg, func(address netip.Addr) bool { return address.IsLoopback() })
		if err != nil {
			t.Fatal(err)
		}
		var sends sync.WaitGroup
		for range 8 {
			sends.Go(func() {
				if err := sender.SendMessage(context.Background(), "b@example.invalid", NotificationTemplate, MessagePayload{Title: "t", Line: "l"}); err != nil {
					t.Errorf("%s: %v", name, err)
				}
			})
		}
		sends.Wait()
		if len(sink.Mails()) != 8 {
			t.Fatalf("%s: %d mails, want 8", name, len(sink.Mails()))
		}
	}
}

package mail

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/netip"
	"slices"
	"syscall"
	"time"

	"github.com/wneessen/go-mail/smtp"
)

// dialer opens the connection to a mail server. go-mail only limits the time to
// connect: a server that then says nothing would hold the sender, and with it
// every other mail, forever. So the time of the whole send also bounds every
// read and write.
//
// allowed, when set, says which addresses may be reached at all.
func dialer(host string, ssl bool, allowed func(netip.Addr) bool) func(ctx context.Context, network, address string) (net.Conn, error) {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		plain := &net.Dialer{}
		if allowed != nil {
			plain.Control = func(_, address string, _ syscall.RawConn) error {
				target, err := netip.ParseAddrPort(address)
				if err != nil {
					return err
				}
				if !allowed(target.Addr().Unmap()) {
					return ErrPrivateAddress
				}
				return nil
			}
		}
		raw, err := plain.DialContext(ctx, network, address)
		if err != nil {
			return nil, err
		}
		connection := raw
		if until, limited := ctx.Deadline(); limited {
			connection = &boundedConn{Conn: raw, until: until}
			if err := connection.SetDeadline(until); err != nil {
				_ = raw.Close()
				return nil, err
			}
		}
		if !ssl {
			return connection, nil
		}
		secure := tls.Client(connection, &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12})
		if err := secure.HandshakeContext(ctx); err != nil {
			_ = raw.Close()
			return nil, err
		}
		return secure, nil
	}
}

// boundedConn never lets a deadline move past the end of the send.
type boundedConn struct {
	net.Conn
	until time.Time
}

func (connection *boundedConn) bound(at time.Time) time.Time {
	if at.IsZero() || at.After(connection.until) {
		return connection.until
	}
	return at
}

func (connection *boundedConn) SetDeadline(at time.Time) error {
	return connection.Conn.SetDeadline(connection.bound(at))
}

func (connection *boundedConn) SetReadDeadline(at time.Time) error {
	return connection.Conn.SetReadDeadline(connection.bound(at))
}

func (connection *boundedConn) SetWriteDeadline(at time.Time) error {
	return connection.Conn.SetWriteDeadline(connection.bound(at))
}

// signIn picks the way to sign in. go-mail's own choice does not see that our
// dialer already encrypted the connection, and would then refuse the plain
// ways, which are all that most mail servers offer.
type signIn struct {
	username, password, host string
	chosen                   smtp.Auth
}

var errNoSignIn = errors.New("the mail server offers no way to sign in that we support")

func (auth *signIn) Start(server *smtp.ServerInfo) (string, []byte, error) {
	switch {
	case !server.TLS:
		return "", nil, errors.New("the connection to the mail server is not encrypted")
	case slices.Contains(server.Auth, "PLAIN"):
		auth.chosen = smtp.PlainAuth("", auth.username, auth.password, auth.host, false)
	case slices.Contains(server.Auth, "LOGIN"):
		auth.chosen = smtp.LoginAuth(auth.username, auth.password, auth.host, false)
	case slices.Contains(server.Auth, "CRAM-MD5"):
		auth.chosen = smtp.CRAMMD5Auth(auth.username, auth.password)
	default:
		return "", nil, errNoSignIn
	}
	return auth.chosen.Start(server)
}

func (auth *signIn) Next(fromServer []byte, more bool) ([]byte, error) {
	return auth.chosen.Next(fromServer, more)
}

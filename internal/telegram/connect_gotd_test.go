package telegram

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strings"
	"testing"

	"github.com/gotd/td/telegram/dcs"
	"github.com/gotd/td/transport"
)

func TestConnectDialDiagnostics(t *testing.T) {
	const target = "private-endpoint.example:443"
	const secret = "proxy-credential-marker"
	for _, tc := range []struct {
		transport string
		err       error
		result    string
	}{
		{"tcp", nil, "ready"},
		{"proxy", fmt.Errorf("%s: %w", secret, context.DeadlineExceeded), "timeout"},
	} {
		t.Run(tc.transport, func(t *testing.T) {
			conn, peer := net.Pipe()
			defer conn.Close()
			defer peer.Close()
			d := gotdLoginDriver{
				transport: tc.transport,
				dial: func(_ context.Context, network, addr string) (net.Conn, error) {
					if network != "tcp" || addr != target {
						t.Fatalf("dial arguments = %q, %q", network, addr)
					}
					if tc.err != nil {
						return nil, tc.err
					}
					return conn, nil
				},
			}
			var logs bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&logs, nil)).With("request_id", "connect-42")
			got, err := d.logDial(logger)(t.Context(), "tcp", target)
			if !errors.Is(err, tc.err) || (got == conn) != (tc.err == nil) {
				t.Fatalf("dial result = %v, %v", got, err)
			}
			out := logs.String()
			assertConnectLog(t, out, `"request_id":"connect-42"`, `"phase":"dial"`, `"transport":"`+tc.transport+`"`, `"result":"started"`)
			assertConnectLog(t, out, `"request_id":"connect-42"`, `"phase":"dial"`, `"result":"`+tc.result+`"`, `"duration_ms":`)
			if strings.Contains(out, "mtproto_start") {
				t.Error("candidate dial logged MTProto startup")
			}
			if strings.Contains(out, target) || strings.Contains(out, secret) {
				t.Fatalf("dial log contains endpoint or error text: %s", out)
			}
		})
	}
}

type primaryResolverStub struct {
	dcs.Resolver
	err error
}

func (r *primaryResolverStub) Primary(context.Context, int, dcs.List) (transport.Conn, error) {
	return nil, r.err
}

func TestConnectMTProtoStartFollowsTransportSelection(t *testing.T) {
	var logs bytes.Buffer
	source := &primaryResolverStub{err: context.DeadlineExceeded}
	logger := slog.New(slog.NewJSONHandler(&logs, nil)).With("request_id", "connect-42")
	resolver := &loginResolver{Resolver: source, logger: logger}
	if _, err := resolver.Primary(t.Context(), 2, dcs.List{}); !errors.Is(err, source.err) {
		t.Fatalf("failed transport selection: %v", err)
	}
	if logs.Len() != 0 {
		t.Fatalf("failed transport selection logged MTProto startup: %s", logs.String())
	}
	source.err = nil
	for range 2 {
		if _, err := resolver.Primary(t.Context(), 2, dcs.List{}); err != nil {
			t.Fatalf("successful transport selection: %v", err)
		}
	}
	assertConnectLog(t, logs.String(), `"request_id":"connect-42"`, `"phase":"mtproto_start"`, `"result":"started"`)
	if count := strings.Count(logs.String(), `"phase":"mtproto_start"`); count != 1 {
		t.Fatalf("logged MTProto startup %d times", count)
	}
}

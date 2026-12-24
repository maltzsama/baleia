package sqe

import (
	"context"
	"crypto/tls"
	"encoding/pem"
	"errors"
	"net"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/apache/arrow-go/v18/arrow/flight"
	"github.com/apache/arrow-go/v18/arrow/flight/flightsql"
	"github.com/maltzsama/baleia/internal/connections"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"
)

// stub answers GetCatalogs with code.
type stub struct {
	flightsql.BaseServer
	code codes.Code
}

func (s *stub) GetFlightInfoCatalogs(_ context.Context, desc *flight.FlightDescriptor) (*flight.FlightInfo, error) {
	if s.code != codes.OK {
		return nil, status.Error(s.code, "refused")
	}
	return &flight.FlightInfo{FlightDescriptor: desc}, nil
}

func serve(t *testing.T, code codes.Code, opts ...grpc.ServerOption) (host, port string) {
	t.Helper()
	s := flight.NewServerWithMiddleware(nil, opts...)
	s.RegisterFlightService(flightsql.NewFlightServer(&stub{code: code}))
	if err := s.Init("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	go func() { _ = s.Serve() }()
	t.Cleanup(s.Shutdown)
	host, port, err := net.SplitHostPort(s.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	return host, port
}

func provider(t *testing.T, o connections.DialerOptions) *Provider {
	t.Helper()
	d, err := connections.NewDialer(o)
	if err != nil {
		t.Fatal(err)
	}
	return New(d)
}

// testCertificate is httptest's certificate for 127.0.0.1 and its PEM.
func testCertificate(t *testing.T) (tls.Certificate, string) {
	t.Helper()
	ts := httptest.NewTLSServer(nil)
	t.Cleanup(ts.Close)
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ts.Certificate().Raw})
	return ts.TLS.Certificates[0], string(ca)
}

func TestMetadata(t *testing.T) {
	t.Parallel()
	p := provider(t, connections.DialerOptions{})
	if p.Kind() != "sqe" || p.EngineKind() != "sqe" || p.Label() != "SQE" || p.Family() != connections.FamilyEngine {
		t.Errorf("identity = %q, %q, %q, %q", p.Kind(), p.EngineKind(), p.Label(), p.Family())
	}
	if got := connections.CatalogSourceKindsOf(p); !slices.Equal(got, []connections.Kind{connections.KindPolaris}) {
		t.Errorf("catalog sources = %v", got)
	}
	if !slices.Equal(p.Roles(), []connections.Role{connections.RoleFederated}) {
		t.Errorf("roles = %v", p.Roles())
	}
	if m := p.Meta(); m.Category != connections.CategoryEngine || len(m.AccessModes) != 0 {
		t.Errorf("meta = %+v", m)
	}
	if st := p.Status().State; st != connections.StateExperimental {
		t.Errorf("state = %q", st)
	}
	if slices.ContainsFunc(p.ConfigSchema(), connections.Field.Secret) {
		t.Error("an sqe connection must store no credential")
	}
	if _, err := p.OpenMetadata(context.Background(), connections.Config{}); !errors.Is(err, connections.ErrUnsupported) {
		t.Errorf("OpenMetadata = %v", err)
	}
}

func TestValidate(t *testing.T) {
	t.Parallel()
	p := provider(t, connections.DialerOptions{})
	_, ca := testCertificate(t)
	for _, tc := range []struct {
		name   string
		values map[string]string
		field  string // the refused field, empty when valid
	}{
		{name: "defaults", values: map[string]string{"host": "h", "port": "1"}},
		{name: "custom ca", values: map[string]string{"host": "h", "port": "1", "ca_cert": ca}},
		{name: "no host", values: map[string]string{"port": "1"}, field: "host"},
		{name: "host with a path", values: map[string]string{"host": "h/x", "port": "1"}, field: "host"},
		{name: "port out of range", values: map[string]string{"host": "h", "port": "0"}, field: "port"},
		{name: "ca is not pem", values: map[string]string{"host": "h", "port": "1", "ca_cert": "nope"}, field: "ca_cert"},
		{name: "ca without tls", values: map[string]string{"host": "h", "port": "1", "tls": "false", "ca_cert": ca}, field: "ca_cert"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			out, err := p.Validate(connections.Config{Values: tc.values})
			if tc.field == "" {
				if err != nil || out.Values["tls"] != "true" {
					t.Fatalf("Validate = %v, %v", out.Values, err)
				}
				return
			}
			var ve *connections.ValidationError
			if !errors.As(err, &ve) || ve.Fields[0].Key != tc.field {
				t.Fatalf("err = %v, want field %q", err, tc.field)
			}
		})
	}
}

func TestPing(t *testing.T) {
	t.Parallel()
	cert, ca := testCertificate(t)
	withTLS := grpc.Creds(credentials.NewServerTLSFromCert(&cert))
	for _, tc := range []struct {
		name string
		code codes.Code
		opts []grpc.ServerOption
		cfg  map[string]string
		ok   bool
	}{
		{name: "answers", code: codes.OK, cfg: map[string]string{"tls": "false"}, ok: true},
		{name: "asks for a token", code: codes.Unauthenticated, cfg: map[string]string{"tls": "false"}, ok: true},
		{name: "denies the caller", code: codes.PermissionDenied, cfg: map[string]string{"tls": "false"}, ok: true},
		{name: "fails", code: codes.Internal, cfg: map[string]string{"tls": "false"}},
		{name: "custom ca", code: codes.Unauthenticated, opts: []grpc.ServerOption{withTLS}, cfg: map[string]string{"ca_cert": ca}, ok: true},
		{name: "unknown ca", code: codes.Unauthenticated, opts: []grpc.ServerOption{withTLS}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			values := map[string]string{}
			values["host"], values["port"] = serve(t, tc.code, tc.opts...)
			for k, v := range tc.cfg {
				values[k] = v
			}
			err := provider(t, connections.DialerOptions{}).Ping(context.Background(), connections.Config{Values: values})
			if (err == nil) != tc.ok {
				t.Errorf("Ping = %v, want ok=%v", err, tc.ok)
			}
		})
	}
}

func TestPingNoAnswer(t *testing.T) {
	t.Parallel()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	host, port, _ := net.SplitHostPort(l.Addr().String())
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	cfg := connections.Config{Values: map[string]string{"host": host, "port": port, "tls": "false"}}

	err = provider(t, connections.DialerOptions{}).Ping(context.Background(), cfg)
	if err == nil || errors.Is(err, connections.ErrDeniedNetwork) {
		t.Errorf("unreachable: Ping = %v", err)
	}
	err = provider(t, connections.DialerOptions{DenyCIDRs: []string{"127.0.0.0/8"}}).Ping(context.Background(), cfg)
	if !errors.Is(err, connections.ErrDeniedNetwork) {
		t.Errorf("denied: Ping = %v, want ErrDeniedNetwork", err)
	}
}

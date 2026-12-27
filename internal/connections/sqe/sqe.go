// Package sqe is the provider of SQE, an experimental federated engine that
// speaks Arrow Flight SQL (docs/adr/0032). A connection holds no credentials:
// every user brings their own token.
package sqe

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net"
	"strings"
	"time"

	arrowflightsql "github.com/apache/arrow-go/v18/arrow/flight/flightsql"
	"github.com/maltzsama/baleia/internal/connections"
	"github.com/maltzsama/baleia/internal/connections/flightsql"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const pingTimeout = 30 * time.Second

// Provider is the SQE connection provider.
type Provider struct {
	dialer *connections.Dialer
}

// New returns the provider; it dials through d.
func New(d *connections.Dialer) *Provider { return &Provider{dialer: d} }

func (*Provider) Kind() connections.Kind     { return connections.KindSQE }
func (*Provider) Label() string              { return "SQE" }
func (*Provider) Family() connections.Family { return connections.FamilyEngine }
func (*Provider) Roles() []connections.Role {
	return []connections.Role{connections.RoleFederated}
}
func (*Provider) EngineKind() string { return "sqe" }

// CatalogSourceKinds implements connections.CatalogSourced: SQE's catalogs are
// Polaris's.
func (*Provider) CatalogSourceKinds() []connections.Kind {
	return []connections.Kind{connections.KindPolaris}
}

// Meta implements connections.Provider (ADR 0021). An engine-family resource
// has no data access mode (D.2).
func (*Provider) Meta() connections.TypeMeta {
	return connections.TypeMeta{
		Description: "SQE federated query engine for Iceberg, over Arrow Flight SQL.",
		Category:    connections.CategoryEngine,
	}
}

func (*Provider) Status() connections.Status {
	return connections.Status{State: connections.StateExperimental}
}

func (*Provider) ConfigSchema() []connections.Field {
	return []connections.Field{
		{Key: "host", Label: "Host", Type: connections.FieldText, Required: true},
		{Key: "port", Label: "Port", Type: connections.FieldInt, Required: true},
		{Key: "tls", Label: "TLS", Type: connections.FieldBool, Default: "true", ExposesUserTokenWhenOff: true, Help: "Without TLS, each user's access token crosses the network unencrypted: whoever can read the traffic can act as that user"},
		{Key: "ca_cert", Label: "CA certificate", Type: connections.FieldTextarea, Help: "PEM bundle trusted for the server's certificate, besides the system roots"},
	}
}

func (p *Provider) Validate(cfg connections.Config) (connections.Config, error) {
	out, err := connections.ValidateSchema(p.ConfigSchema(), cfg)
	if err != nil {
		return out, err
	}
	fail := func(key, msg string) (connections.Config, error) {
		return connections.Config{}, &connections.ValidationError{Fields: []connections.FieldError{{Key: key, Message: msg}}}
	}
	if err := connections.Port(out.Values["port"]); err != nil {
		return fail("port", err.Error())
	}
	if strings.ContainsAny(out.Values["host"], "/ ,@?#") {
		return fail("host", "must be a single host name or address")
	}
	if ca := out.Values["ca_cert"]; ca != "" {
		if out.Values["tls"] == "false" {
			return fail("ca_cert", "needs TLS")
		}
		if !x509.NewCertPool().AppendCertsFromPEM([]byte(ca)) {
			return fail("ca_cert", "not a PEM certificate bundle")
		}
	}
	return out, nil
}

// TLSConfig is nil when the connection has TLS off.
func TLSConfig(cfg connections.Config) *tls.Config {
	if cfg.Value("tls") == "false" {
		return nil
	}
	out := &tls.Config{ServerName: cfg.Value("host"), MinVersion: tls.VersionTLS12}
	if ca := cfg.Value("ca_cert"); ca != "" {
		pool, err := x509.SystemCertPool()
		if err != nil {
			pool = x509.NewCertPool()
		}
		// Validate rejects a bundle with no certificate; one that slips
		// through adds no root, so the handshake fails closed.
		pool.AppendCertsFromPEM([]byte(ca))
		out.RootCAs = pool
	}
	return out
}

// Ping checks that the server answers, without credentials.
func (p *Provider) Ping(ctx context.Context, cfg connections.Config) error {
	ctx, cancel := context.WithTimeout(ctx, pingTimeout)
	defer cancel()
	addr := net.JoinHostPort(cfg.Value("host"), cfg.Value("port"))
	client, err := flightsql.Dial(ctx, p.dialer, addr, TLSConfig(cfg))
	if err != nil {
		return flightsql.MapError(err)
	}
	defer func() { _ = client.Close() }()
	return flightsql.MapError(Probe(ctx, client))
}

// Probe asks for the catalogs over a client that sends no credentials. SQE
// refuses a call that has no token, so a refusal proves it is there.
func Probe(ctx context.Context, client *arrowflightsql.Client) error {
	_, err := client.GetCatalogs(ctx)
	switch status.Code(err) {
	case codes.OK, codes.Unauthenticated, codes.PermissionDenied:
		return nil
	}
	return err
}

// OpenMetadata needs a user's token, which a connection does not have (#1415).
func (*Provider) OpenMetadata(context.Context, connections.Config) (connections.MetadataReader, error) {
	return nil, connections.ErrUnsupported
}

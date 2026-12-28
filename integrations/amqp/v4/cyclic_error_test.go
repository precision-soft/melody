package amqp

import (
    "context"
    "crypto/tls"
    nethttp "net/http"
    "net/http/httptest"
    "strings"
    "testing"
)

func TestProvider_DialReturnsOnACyclicTlsVerifierError(t *testing.T) {
    server := httptest.NewTLSServer(nethttp.HandlerFunc(func(nethttp.ResponseWriter, *nethttp.Request) {}))
    defer server.Close()

    provider := NewProvider("melody", ProviderConfig{TlsConfig: &tls.Config{
        InsecureSkipVerify: true,
        VerifyConnection:   func(tls.ConnectionState) error { return newCyclicChainError() },
    }})
    dialer := provider.Dialer("amqps://guest:guest@" + strings.TrimPrefix(server.URL, "https://") + "/")

    assertReturnsOnACyclicChain(t, func() {
        _, dialErr := dialer(context.Background())
        if nil == dialErr {
            t.Error("expected the verifier's failure")
        }
    })
}

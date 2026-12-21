package bunorm

import (
    "context"
    "database/sql"
    "database/sql/driver"
    "errors"
    "fmt"
    "io"
    "net"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/exception"
)

var errOutageClassified = errors.New("server shutting down")

type outageClassifyingProvider struct {
    fakeProvider
}

func (instance *outageClassifyingProvider) IsConnectionFailure(err error) bool {
    return true == errors.Is(err, errOutageClassified) || true == errors.Is(err, context.Canceled)
}

func newOutageRegistry(t *testing.T) *ManagerRegistry {
    t.Helper()

    registry, registryErr := NewManagerRegistry(
        []ProviderDefinition{
            ProviderDefinition{Name: "classifying", Provider: &outageClassifyingProvider{}, Parameters: testConnectionParameters, IsDefault: true},
            ProviderDefinition{Name: "plain", Provider: &fakeProvider{}, Parameters: testConnectionParameters},
        },
        ManagerRegistryConfig{Logger: &fakeLogger{}},
    )
    if nil != registryErr {
        t.Fatalf("registry: %v", registryErr)
    }

    return registry
}

func TestManagerRegistry_IsOutageReadsTheSignsOfADatabaseThatDoesNotAnswerOnEveryConnection(t *testing.T) {
    registry := newOutageRegistry(t)

    _, unansweredDialErr := (&net.Dialer{Deadline: time.Now().Add(-time.Second)}).Dial("tcp", "127.0.0.1:1")
    if false == errors.Is(unansweredDialErr, context.DeadlineExceeded) {
        t.Fatalf("expected net to answer its own dial timeout as the deadline, got %v", unansweredDialErr)
    }

    for label, failure := range map[string]error{
        "an open the provider filed unreachable": MarkDatabaseUnreachable(errors.New("dial refused")),
        "a broken connection":                    fmt.Errorf("query: %w", driver.ErrBadConn),
        "a connection cut mid-read":              fmt.Errorf("query: %w", io.ErrUnexpectedEOF),
        "a connection closed by the server":      io.EOF,
        "a dial its host never answered":         fmt.Errorf("query: %w", unansweredDialErr),
        "an open whose budget the host used up":  MarkDatabaseUnreachable(fmt.Errorf("ping: %w", context.DeadlineExceeded)),
        "a refused dial":                         &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")},
    } {
        for _, name := range []string{"classifying", "plain", "unknown"} {
            if false == registry.IsOutage(name, failure) {
                t.Fatalf("expected %s on %q judged an outage", label, name)
            }
        }
    }
}

func TestManagerRegistry_IsOutageAsksOnlyTheProviderOfTheNamedConnection(t *testing.T) {
    registry := newOutageRegistry(t)
    failure := fmt.Errorf("query: %w", errOutageClassified)

    if false == registry.IsOutage("classifying", failure) {
        t.Fatal("expected the failure the connection's provider classifies judged an outage")
    }

    if true == registry.IsOutage("plain", failure) || true == registry.IsOutage("unknown", failure) {
        t.Fatal("expected a provider that classifies nothing, and an unknown name, to leave the failure unjudged")
    }
}

func TestManagerRegistry_ANilRegistryJudgesTheSignsWithoutAClassifier(t *testing.T) {
    var registry *ManagerRegistry

    if false == registry.IsOutage("any", driver.ErrBadConn) || true == registry.IsOutage("any", errOutageClassified) {
        t.Fatal("expected a nil registry to judge the driver's signs and leave a provider's classification out")
    }

    if false == exception.IsInfrastructureFailure(registry.MarkOutage("any", io.EOF)) {
        t.Fatal("expected a nil registry to mark an outage")
    }
}

func TestManagerRegistry_IsOutageLeavesTheCallersOwnEndAndEveryOtherFailureOut(t *testing.T) {
    registry := newOutageRegistry(t)

    for label, failure := range map[string]error{
        "no failure":                           nil,
        "a caller that left":                   context.Canceled,
        "a caller out of time":                 fmt.Errorf("query: %w", context.DeadlineExceeded),
        "a cancel the provider would classify": fmt.Errorf("query: %w", context.Canceled),
        "a dial the caller cancelled":          &net.OpError{Op: "dial", Net: "tcp", Err: context.Canceled},
        "a read cut by the caller's deadline":  &net.OpError{Op: "read", Net: "tcp", Err: context.DeadlineExceeded},
        "no row":                               sql.ErrNoRows,
        "a refusal of the caller":              errors.New("name is required"),
    } {
        if true == registry.IsOutage("classifying", failure) {
            t.Fatalf("expected %s left out of the outage", label)
        }
    }
}

func TestManagerRegistry_MarkOutageMarksAnOutageAsAnInfrastructureFailureAndReturnsTheRestAsItWas(t *testing.T) {
    registry := newOutageRegistry(t)

    outage := fmt.Errorf("query: %w", driver.ErrBadConn)
    marked := registry.MarkOutage("plain", outage)
    if false == exception.IsInfrastructureFailure(marked) || false == errors.Is(marked, driver.ErrBadConn) {
        t.Fatalf("expected the outage marked with its cause kept, got %v", marked)
    }

    refusal := errors.New("name is required")
    if returned := registry.MarkOutage("plain", refusal); refusal != returned {
        t.Fatalf("expected a refusal returned as it was, got %v", returned)
    }

    if nil != registry.MarkOutage("plain", nil) {
        t.Fatal("expected no failure to stay none")
    }
}

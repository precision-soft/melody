package bunorm

import (
    "context"
    "net"
    "strconv"
    "strings"

    "github.com/uptrace/bun"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
)

/* Provider opens the connection pools a definition names, one door per purpose; see the README. */
type Provider interface {
    Open(runtimeInstance containercontract.Runtime, parameters ConnectionParameters, logger loggingcontract.Logger) (*bun.DB, error)

    OpenForMigration(runtimeInstance containercontract.Runtime, parameters ConnectionParameters, logger loggingcontract.Logger) (*bun.DB, error)
}

/* ConnectionParametersValidator is implemented by a provider that can name, before any open, the parameters it will never open with; NewManagerRegistry asks it for every definition it is handed, so the refusal surfaces at construction instead of at the first open. */
type ConnectionParametersValidator interface {
    ValidateConnectionParameters(parameters ConnectionParameters) error
}

/* ConnectionFailureClassifier tells, from a failed query, that a connection or its server is gone; see the README. */
type ConnectionFailureClassifier interface {
    IsConnectionFailure(err error) bool
}

/* ConnectionProber judges a pool's server over one connection dialled outside the pool; the splitter requires it of every replica's provider. */
type ConnectionProber interface {
    ProbeConnection(ctx context.Context, database *bun.DB) error
}

/* ValidateHost answers a refusal under ErrConnectionHostIsInvalid for a host carrying a colon that is not an IPv6 literal, bracketed or not, a zone admitted, since the dialer reads every such host as one and a host:port written there fails its lookup and reads as an outage. */
func ValidateHost(host string) error {
    if false == strings.Contains(host, ":") {
        return nil
    }

    literal := host
    if true == strings.HasPrefix(literal, "[") && true == strings.HasSuffix(literal, "]") {
        literal = literal[1 : len(literal)-1]
    }
    if zone := strings.IndexByte(literal, '%'); -1 != zone {
        literal = literal[:zone]
    }

    if nil != net.ParseIP(literal) {
        return nil
    }

    return exception.NewError(ErrConnectionHostIsInvalid.Error(), map[string]any{"host": host, "field": "ConnectionParameters.Host"}, ErrConnectionHostIsInvalid)
}

/* ValidatePort answers nil for a port left out, which takes the provider's default, and for a decimal port from 1 to 65535, and a refusal under ErrConnectionPortIsInvalid otherwise, since a port the dialer cannot read reaches it as a host name lookup and reads as an outage. */
func ValidatePort(port string) error {
    if "" == port {
        return nil
    }

    value, parseErr := strconv.Atoi(port)
    if nil != parseErr || 1 > value || 65535 < value || strconv.Itoa(value) != port {
        return exception.NewError(ErrConnectionPortIsInvalid.Error(), map[string]any{"port": port, "field": "ConnectionParameters.Port"}, ErrConnectionPortIsInvalid)
    }

    return nil
}

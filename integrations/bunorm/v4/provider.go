package bunorm

import (
    "net"
    "strconv"
    "strings"

    "github.com/uptrace/bun"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
)

/* Provider opens the connection pools a definition names, one door per purpose, each under the runtime it is handed: the registry hands the caller's runtime over a context its own Close also ends, so a retry loop that waits on the context as well as the clock stops when the caller leaves or the registry closes, instead of sleeping through the whole retry budget. A nil runtime, or one carrying no context, is refused by the door.

   Open answers a fresh pool for request traffic whose ownership transfers to the caller: the registry closes every database it decides not to keep — one handed back beside an error, one that lands after Close — so an implementation handing out a shared or memoized *bun.DB from Open would have its live pool closed underneath it.

   OpenForMigration answers the connection the migration commands run on. The pool Open answers carries driver-level read and write deadlines sized for requests, and a legitimate DDL statement that runs past them — an ALTER TABLE adding constraints on a large table — is cut mid-statement, outside any transaction the database would roll back; a provider with such deadlines opens the same database with them lifted. A provider with nothing to tune answers Open's pool: func (instance *P) OpenForMigration(runtimeInstance, parameters, logger) (*bun.DB, error) { return instance.Open(runtimeInstance, parameters, logger) }. The registry keeps what it answers as the name's migration connection, shared by every caller and closed with the last CloseMigrationDatabase; an answer that is the very *bun.DB the registry already holds as the name's pool, compared by identity, is shared with that pool instead, neither kept as a migration connection nor closed by CloseMigrationDatabase. */
type Provider interface {
    Open(runtimeInstance containercontract.Runtime, parameters ConnectionParameters, logger loggingcontract.Logger) (*bun.DB, error)

    OpenForMigration(runtimeInstance containercontract.Runtime, parameters ConnectionParameters, logger loggingcontract.Logger) (*bun.DB, error)
}

/* ConnectionParametersValidator is implemented by a provider that can name, before any open, the parameters it will never open with; NewManagerRegistry asks it for every definition it is handed, so the refusal surfaces at construction instead of at the first open. */
type ConnectionParametersValidator interface {
    ValidateConnectionParameters(parameters ConnectionParameters) error
}

/* ConnectionFailureClassifier is implemented by a provider that can tell, from a failed query, that its connection or its server is gone, in the shapes its driver answers that the framework does not read; a read/write splitter verifies a replica that answered one, and the provider's answer is added to the framework's own reading. */
type ConnectionFailureClassifier interface {
    IsConnectionFailure(err error) bool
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

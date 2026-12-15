package bunorm

import "errors"

var ErrNoProviderDefinitions = errors.New("no provider definitions are registered")

var ErrMultipleDefaultProviderDefinitions = errors.New("multiple provider definitions are marked as default")

var ErrProviderDefinitionNameIsRequired = errors.New("provider definition name is required")

var ErrProviderDefinitionNameMustBeUnique = errors.New("provider definition name must be unique")

var ErrProviderDefinitionNotFound = errors.New("provider definition not found")

var ErrProviderIsRequired = errors.New("provider is required")

var ErrConnectionHostIsRequired = errors.New("connection host is required")

var ErrConnectionDatabaseIsRequired = errors.New("connection database is required")

var ErrConnectionPortIsInvalid = errors.New("connection port is not a decimal port from 1 to 65535")

var ErrConnectionHostIsInvalid = errors.New("connection host carries a colon and is not an IPv6 literal; set the port in Port")

var ErrUnitOfWorkEnded = errors.New("the unit of work that bound this runtime has ended")

var ErrConnectionParametersRefused = errors.New("connection parameters refused by the provider")

var ErrManagerRegistryClosed = errors.New("manager registry is closed")

var ErrReplicaProviderCannotProbe = errors.New("read replica provider does not implement bunorm.ConnectionProber")

var ErrProbeConnectorNotFound = errors.New("no connector is remembered for the probed pool")

/* openEndedByClose files, under ErrManagerRegistryClosed, the refusal a provider answered when the registry cancelled its open in flight at close: errors.Is answers the registry's class, and the link unwraps to the provider's refusal — the cancellation the registry's close signal brought — so the cause chain still says how the open ended. */
type openEndedByClose struct {
    openErr error
}

func (instance *openEndedByClose) Error() string {
    return ErrManagerRegistryClosed.Error()
}

func (instance *openEndedByClose) Is(target error) bool {
    return target == ErrManagerRegistryClosed
}

func (instance *openEndedByClose) Unwrap() error {
    return instance.openErr
}

var ErrProviderReturnedNilDatabase = errors.New("provider returned neither a database nor an error")

/* ErrDatabaseUnreachable is the class of an open failure the provider classified as transient, the outage a ReadWriteSplitter absorbs. */
var ErrDatabaseUnreachable = errors.New("database unreachable")

/* MarkDatabaseUnreachable files an open failure under ErrDatabaseUnreachable, keeping the driver error reachable; see the README. */
func MarkDatabaseUnreachable(openErr error) error {
    return &unreachableDatabase{openErr: openErr}
}

type unreachableDatabase struct {
    openErr error
}

func (instance *unreachableDatabase) Error() string {
    return ErrDatabaseUnreachable.Error()
}

func (instance *unreachableDatabase) Is(target error) bool {
    return target == ErrDatabaseUnreachable
}

func (instance *unreachableDatabase) Unwrap() error {
    return instance.openErr
}

/* ErrProbeInconclusive: the server answered without judging the replica, as at its connection cap, so nothing is marked. */
var ErrProbeInconclusive = errors.New("replica probe inconclusive")

/* MarkProbeInconclusive files a probe failure under ErrProbeInconclusive, keeping the driver error reachable; see the README. */
func MarkProbeInconclusive(probeErr error) error {
    return &inconclusiveProbe{probeErr: probeErr}
}

type inconclusiveProbe struct {
    probeErr error
}

func (instance *inconclusiveProbe) Error() string {
    return ErrProbeInconclusive.Error()
}

func (instance *inconclusiveProbe) Is(target error) bool {
    return target == ErrProbeInconclusive
}

func (instance *inconclusiveProbe) Unwrap() error {
    return instance.probeErr
}

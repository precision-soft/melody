package outbox

import (
    "context"
    "errors"
    "fmt"
    "math"
    "reflect"
    "strings"
    "sync"
    "testing"
    "time"
    "unicode/utf8"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/precision-soft/melody/v4/lock"
    lockcontract "github.com/precision-soft/melody/v4/lock/contract"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    "github.com/precision-soft/melody/v4/messagebus"
    messagebuscontract "github.com/precision-soft/melody/v4/messagebus/contract"
)

type logRecord struct {
    level      loggingcontract.Level
    message    string
    logContext loggingcontract.Context
}

type recordingLogger struct {
    mutex   sync.Mutex
    records []logRecord
}

func (instance *recordingLogger) Log(level loggingcontract.Level, message string, logContext loggingcontract.Context) {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    instance.records = append(instance.records, logRecord{level: level, message: message, logContext: logContext})
}

func (instance *recordingLogger) errorRecords() []logRecord {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    records := make([]logRecord, 0, len(instance.records))
    for _, record := range instance.records {
        if loggingcontract.LevelError == record.level {
            records = append(records, record)
        }
    }

    return records
}

func (instance *recordingLogger) Debug(message string, logContext loggingcontract.Context) {
    instance.Log(loggingcontract.LevelDebug, message, logContext)
}

func (instance *recordingLogger) Info(message string, logContext loggingcontract.Context) {
    instance.Log(loggingcontract.LevelInfo, message, logContext)
}

func (instance *recordingLogger) Warning(message string, logContext loggingcontract.Context) {
    instance.Log(loggingcontract.LevelWarning, message, logContext)
}

func (instance *recordingLogger) Error(message string, logContext loggingcontract.Context) {
    instance.Log(loggingcontract.LevelError, message, logContext)
}

func (instance *recordingLogger) Emergency(message string, logContext loggingcontract.Context) {
    instance.Log(loggingcontract.LevelEmergency, message, logContext)
}

func (instance *recordingLogger) Enabled(level loggingcontract.Level) bool {
    return true
}

func (instance *recordingLogger) CauseChainDepth() int {
    return 8
}

func (instance *recordingLogger) errorMessages() []string {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    messages := make([]string, 0, len(instance.records))
    for _, record := range instance.records {
        if loggingcontract.LevelError != record.level {
            continue
        }

        messages = append(messages, record.message)
    }

    return messages
}

var _ loggingcontract.Logger = (*recordingLogger)(nil)

type fakeLocker struct {
    acquire   bool
    lock      *fakeLock
    ttls      []bound.Duration
    names     []string
    createErr error
}

func (instance *fakeLocker) CreateLock(name string, options lockcontract.CreateLockOptions) (lockcontract.Lock, error) {
    instance.ttls = append(instance.ttls, options.Ttl)
    instance.names = append(instance.names, name)

    if nil != instance.createErr {
        return nil, instance.createErr
    }

    if nil != instance.lock {
        return instance.lock, nil
    }

    return &fakeLock{acquire: instance.acquire}, nil
}

type fakeLock struct {
    acquire            bool
    acquireErr         error
    refreshErr         error
    refreshCalls       int
    refreshTtls        []bound.Duration
    releaseErr         error
    releaseCalls       int
    releaseContextErr  error
    releaseHasDeadline bool
    releaseRemaining   time.Duration
}

func (instance *fakeLock) Acquire(_ containercontract.Runtime) (bool, error) {
    return instance.acquire, instance.acquireErr
}

func (instance *fakeLock) Release(runtimeInstance containercontract.Runtime) error {
    instance.releaseCalls++
    instance.releaseContextErr = runtimeInstance.Context().Err()
    deadline, hasDeadline := runtimeInstance.Context().Deadline()
    instance.releaseHasDeadline = hasDeadline
    instance.releaseRemaining = time.Until(deadline)

    return instance.releaseErr
}

func (instance *fakeLock) Refresh(_ containercontract.Runtime, options lockcontract.RefreshOptions) error {
    instance.refreshCalls++
    instance.refreshTtls = append(instance.refreshTtls, options.Ttl)

    return instance.refreshErr
}

func TestRelay_PublishesDueMessageAndMarksSent(t *testing.T) {
    repository := &fakeRepository{due: []Pending{{Id: 1, TypeName: "string", Payload: []byte("hello"), Attempts: 0}}}
    transport := &fakeTransport{}

    relay := NewRelay(repository, transport, &stringCodec{}, RelayConfig{})

    published, runErr := relay.RunOnce(relayTestRuntime())
    if nil != runErr {
        t.Fatalf("run once: %v", runErr)
    }

    if 1 != published {
        t.Fatalf("expected one published message, got %d", published)
    }

    if 1 != len(transport.sent) || "hello" != transport.sent[0] {
        t.Fatalf("expected the message published to the transport, got %+v", transport.sent)
    }

    if 1 != len(repository.calls) || "sent" != repository.calls[0].kind {
        t.Fatalf("expected the row to be marked sent, got %+v", repository.calls)
    }
}

func TestRelay_RunOnceRefusesANilRuntimeNamingTheDoor(t *testing.T) {
    repository := &fakeRepository{due: []Pending{{Id: 1, TypeName: "string", Payload: []byte("hello"), Attempts: 0}}}
    relay := NewRelay(repository, &fakeTransport{}, &stringCodec{}, RelayConfig{Locker: &fakeLocker{}})

    published, runErr := relay.RunOnce(nil)
    if 0 != published || nil == runErr || false == strings.Contains(runErr.Error(), "the runtime is nil or carries no context") {
        t.Fatalf("expected the nil runtime refused at the door, got %d %v", published, runErr)
    }

    if 0 != len(repository.calls) {
        t.Fatalf("expected nothing claimed under a refused runtime, got %+v", repository.calls)
    }
}

func TestRelay_StampsOutboxRowIdAsMessageId(t *testing.T) {
    repository := &fakeRepository{due: []Pending{{Id: 42, TypeName: "string", Payload: []byte("hello"), Attempts: 0}}}
    transport := &fakeTransport{}

    relay := NewRelay(repository, transport, &stringCodec{}, RelayConfig{})

    if _, runErr := relay.RunOnce(relayTestRuntime()); nil != runErr {
        t.Fatalf("run once: %v", runErr)
    }

    if 1 != len(transport.envelopes) {
        t.Fatalf("expected one published envelope, got %d", len(transport.envelopes))
    }

    messageId, present := messagebus.MessageId(transport.envelopes[0])
    if false == present {
        t.Fatal("expected the published envelope to carry a message id stamp")
    }

    if "melody-outbox-42" != messageId {
        t.Fatalf("expected the message id derived from the row id, got %q", messageId)
    }
}

func TestRelay_FailedSendReschedulesWithIncrementedAttempts(t *testing.T) {
    repository := &fakeRepository{due: []Pending{{Id: 7, TypeName: "string", Payload: []byte("x"), Attempts: 0}}}
    transport := &fakeTransport{fail: true}

    relay := NewRelay(repository, transport, &stringCodec{}, RelayConfig{})

    published, _ := relay.RunOnce(relayTestRuntime())
    if 0 != published {
        t.Fatalf("expected nothing published on send failure, got %d", published)
    }

    if 1 != len(repository.calls) || "reschedule" != repository.calls[0].kind || 1 != repository.calls[0].attempts {
        t.Fatalf("expected a reschedule with attempts=1, got %+v", repository.calls)
    }
}

func TestRelay_DeadLettersAtMaxAttempts(t *testing.T) {
    repository := &fakeRepository{due: []Pending{{Id: 9, TypeName: "string", Payload: []byte("x"), Attempts: 1}}}
    transport := &fakeTransport{fail: true}

    relay := NewRelay(repository, transport, &stringCodec{}, RelayConfig{MaxAttempts: bound.Of(2)})

    relay.RunOnce(relayTestRuntime())

    if 1 != len(repository.calls) || "dead" != repository.calls[0].kind || 2 != repository.calls[0].attempts {
        t.Fatalf("expected dead-letter at attempts=2, got %+v", repository.calls)
    }
}

func TestRelay_UndecodableMessageIsDeadLettered(t *testing.T) {
    repository := &fakeRepository{due: []Pending{{Id: 3, TypeName: "string", Payload: []byte("x"), Attempts: 0}}}
    transport := &fakeTransport{}

    relay := NewRelay(repository, transport, &stringCodec{failDecode: true}, RelayConfig{})

    relay.RunOnce(relayTestRuntime())

    if 0 != len(transport.sent) {
        t.Fatal("expected nothing published for an undecodable message")
    }

    if 1 != len(repository.calls) || "dead" != repository.calls[0].kind {
        t.Fatalf("expected the poison row to be dead-lettered, got %+v", repository.calls)
    }
}

func TestRelay_DeadLettersPoisonExceedingMaxDeliveryAttempts(t *testing.T) {
    repository := &fakeRepository{due: []Pending{{Id: 5, TypeName: "string", Payload: []byte("x"), Attempts: 0, DeliveryAttempts: 4}}}
    transport := &fakeTransport{}

    relay := NewRelay(repository, transport, &stringCodec{}, RelayConfig{MaxAttempts: bound.Of(2)})

    relay.RunOnce(relayTestRuntime())

    if 0 != len(transport.sent) {
        t.Fatal("expected nothing published for a poison row over the delivery cap")
    }

    if 1 != len(repository.calls) || "dead" != repository.calls[0].kind {
        t.Fatalf("expected the row over the delivery cap to be dead-lettered, got %+v", repository.calls)
    }
}

func TestRelay_DeliversRowAtDeliveryCapBoundary(t *testing.T) {
    repository := &fakeRepository{due: []Pending{{Id: 6, TypeName: "string", Payload: []byte("ok"), Attempts: 0, DeliveryAttempts: 3}}}
    transport := &fakeTransport{}

    relay := NewRelay(repository, transport, &stringCodec{}, RelayConfig{MaxAttempts: bound.Of(2)})

    published, _ := relay.RunOnce(relayTestRuntime())

    if 1 != published || 1 != len(transport.sent) {
        t.Fatalf("expected the row at the cap boundary to be delivered, published %d", published)
    }

    if 1 != len(repository.calls) || "sent" != repository.calls[0].kind {
        t.Fatalf("expected the boundary row to be marked sent, got %+v", repository.calls)
    }
}

type markSentFailingRepository struct {
    fakeRepository
}

func (instance *markSentFailingRepository) MarkSent(_ containercontract.Runtime, _ int64, _ string, _ MarkSentOptions) error {
    return errors.New("mark sent failed")
}

func TestRelay_UnreachedBatchMateIsNotChargedDeliveryAttempt(t *testing.T) {
    repository := &markSentFailingRepository{fakeRepository{due: []Pending{
        {Id: 1, TypeName: "string", Payload: []byte("a"), Attempts: 0, DeliveryAttempts: 0},
        {Id: 2, TypeName: "string", Payload: []byte("b"), Attempts: 0, DeliveryAttempts: 0},
    }}}
    transport := &fakeTransport{}

    relay := NewRelay(repository, transport, &stringCodec{}, RelayConfig{})

    _, runErr := relay.RunOnce(relayTestRuntime())
    if nil == runErr {
        t.Fatal("expected the first row's failing resolution to abort the run")
    }

    if 1 != repository.due[0].DeliveryAttempts {
        t.Fatalf("expected the reached row to be charged exactly one delivery attempt, got %d", repository.due[0].DeliveryAttempts)
    }

    if 0 != repository.due[1].DeliveryAttempts {
        t.Fatalf("expected the unreached batch-mate to be charged no delivery attempt, got %d", repository.due[1].DeliveryAttempts)
    }
}

func TestRelay_CountsMessagePublishedWhenMarkSentFails(t *testing.T) {
    repository := &markSentFailingRepository{fakeRepository{due: []Pending{
        {Id: 1, TypeName: "string", Payload: []byte("a"), Attempts: 0, DeliveryAttempts: 0},
    }}}
    transport := &fakeTransport{}

    relay := NewRelay(repository, transport, &stringCodec{}, RelayConfig{})

    published, runErr := relay.RunOnce(relayTestRuntime())
    if nil == runErr {
        t.Fatal("expected the failing MarkSent to surface")
    }

    if 1 != published || 1 != len(transport.sent) {
        t.Fatalf("expected the sent message to be counted as published, got %d (sent %d)", published, len(transport.sent))
    }
}

func TestNewRelay_RefusesAMaxDeliveryAttemptsAtOrBelowMaxAttemptsNamingBoth(t *testing.T) {
    for _, maxDeliveryAttempts := range []int{1, 5} {
        expectPanicNamingField(t, "RelayConfig.MaxDeliveryAttempts", func() {
            NewRelay(&fakeRepository{}, &fakeTransport{}, &stringCodec{}, RelayConfig{
                MaxAttempts:         bound.Of(5),
                MaxDeliveryAttempts: bound.Of(maxDeliveryAttempts),
            })
        })
    }

    _, resolveErr := resolveRelayConfig(RelayConfig{MaxAttempts: bound.Of(5), MaxDeliveryAttempts: bound.Of(5)})
    errorContext := exception.LogContext(resolveErr, exception.LogContextOptions{})
    if "RelayConfig.MaxAttempts" != errorContext["flooredBy"] || "6" != errorContext["minimum"] {
        t.Fatalf("expected the refusal to name MaxAttempts and the least admitted value 6, got %v", errorContext)
    }

    relay := NewRelay(&fakeRepository{}, &fakeTransport{}, &stringCodec{}, RelayConfig{MaxAttempts: bound.Of(5), MaxDeliveryAttempts: bound.Of(6)})
    if 6 != relay.config.MaxDeliveryAttempts {
        t.Fatalf("expected the least value above MaxAttempts admitted, got %d", relay.config.MaxDeliveryAttempts)
    }
}

func TestRelay_SkipsWorkWhenLeaseNotAcquired(t *testing.T) {
    repository := &fakeRepository{due: []Pending{{Id: 1, TypeName: "string", Payload: []byte("x")}}}
    transport := &fakeTransport{}

    relay := NewRelay(repository, transport, &stringCodec{}, RelayConfig{
        Locker: &fakeLocker{acquire: false},
    })

    published, _ := relay.RunOnce(relayTestRuntime())
    if 0 != published || 0 != len(transport.sent) || 0 != len(repository.calls) {
        t.Fatal("expected no work when the lease is held elsewhere")
    }
}

func TestRelay_ALockerThatRefusesTheLockIsTheRunsError(t *testing.T) {
    refusal := errors.New("the locker refuses the lock")
    repository := &fakeRepository{due: []Pending{{Id: 1, TypeName: "string", Payload: []byte("x")}}}
    transport := &fakeTransport{}

    relay := NewRelay(repository, transport, &stringCodec{}, RelayConfig{Locker: &fakeLocker{createErr: refusal}})

    published, runErr := relay.RunOnce(relayTestRuntime())
    if false == errors.Is(runErr, refusal) || 0 != published || 0 != len(transport.sent) {
        t.Fatalf("expected the locker's refusal as the run's error and no work, got %d %v", published, runErr)
    }
}

func TestRelay_NextBackoffDoesNotOverflowWithLargeMax(t *testing.T) {
    relay := NewRelay(&fakeRepository{}, &fakeTransport{}, &stringCodec{}, RelayConfig{
        Backoff: bound.Backoff{Initial: bound.Of(time.Hour), Max: bound.Of(time.Duration(math.MaxInt64)), Factor: 1000},
    })

    for _, attempts := range []int{1, 3, 8, 20, 100} {
        got := relay.nextBackoff(attempts)
        if 0 >= got {
            t.Fatalf("attempts=%d produced a non-positive backoff %v (overflow)", attempts, got)
        }
        if time.Duration(math.MaxInt64) < got {
            t.Fatalf("attempts=%d exceeded the configured max, got %v", attempts, got)
        }
    }
}

func TestRelay_ALostLeaseDrainsTheClaimedBatchThenReportsTheFailure(t *testing.T) {
    refreshFailure := errors.New("lease lost")

    lock := &fakeLock{acquire: true, refreshErr: refreshFailure}
    repository := &fakeRepository{due: []Pending{
        {Id: 1, TypeName: "string", Payload: []byte("a")},
        {Id: 2, TypeName: "string", Payload: []byte("b")},
        {Id: 3, TypeName: "string", Payload: []byte("c")},
    }}
    transport := &fakeTransport{}

    relay := NewRelay(repository, transport, &stringCodec{}, RelayConfig{
        Locker:   &fakeLocker{lock: lock},
        LockName: "melody:outbox:test",
    })
    relay.config.LockTtl = 2 * time.Nanosecond

    published, runErr := relay.RunOnce(relayTestRuntime())

    if false == errors.Is(runErr, refreshFailure) {
        t.Fatalf("expected the refresh failure to be reported after the batch, got %v", runErr)
    }
    if 3 != published || 3 != len(transport.sent) {
        t.Fatalf("expected the whole claimed batch drained under its claim tokens, published %d, sent %d", published, len(transport.sent))
    }
    if 3 != len(repository.calls) {
        t.Fatalf("expected every claimed row resolved, got %v", repository.calls)
    }
    if 1 != lock.refreshCalls {
        t.Fatalf("expected the refresh not to be tried again after it failed, got %d calls", lock.refreshCalls)
    }
    if "melody:outbox:test" != exception.LogContext(runErr, exception.LogContextOptions{})["lock"] {
        t.Fatalf("expected the reported failure to name the lock, got %v", exception.LogContext(runErr, exception.LogContextOptions{}))
    }
}

func TestRelay_ARepositoryFailureAfterALostLeaseCarriesTheRefreshFailure(t *testing.T) {
    refreshFailure := errors.New("lease lost")

    lock := &fakeLock{acquire: true, refreshErr: refreshFailure}
    repository := &markSentFailingRepository{fakeRepository{due: []Pending{
        {Id: 1, TypeName: "string", Payload: []byte("a")},
        {Id: 2, TypeName: "string", Payload: []byte("b")},
    }}}

    relay := NewRelay(repository, &fakeTransport{}, &stringCodec{}, RelayConfig{
        Locker: &fakeLocker{lock: lock},
    })
    relay.config.LockTtl = 2 * time.Nanosecond

    published, runErr := relay.RunOnce(relayTestRuntime())

    if nil == runErr || true == errors.Is(runErr, refreshFailure) {
        t.Fatalf("expected the repository failure to be the cause, got %v", runErr)
    }
    if false == strings.Contains(runErr.Error(), "lease refresh had already failed") {
        t.Fatalf("expected the outcome to say the lease had been lost, got %v", runErr)
    }
    if "lease lost" != exception.LogContext(runErr, exception.LogContextOptions{})["refreshError"] {
        t.Fatalf("expected the refresh failure in the context, got %v", exception.LogContext(runErr, exception.LogContextOptions{}))
    }
    if 1 != published {
        t.Fatalf("expected the run to end at the failing resolution, published %d", published)
    }
}

func TestRelay_RefreshesLeaseAndDrainsWholeBatch(t *testing.T) {
    lock := &fakeLock{acquire: true}
    repository := &fakeRepository{due: []Pending{
        {Id: 1, TypeName: "string", Payload: []byte("a")},
        {Id: 2, TypeName: "string", Payload: []byte("b")},
    }}
    transport := &fakeTransport{}

    relay := NewRelay(repository, transport, &stringCodec{}, RelayConfig{
        Locker: &fakeLocker{lock: lock},
    })
    relay.config.LockTtl = 2 * time.Nanosecond

    published, runErr := relay.RunOnce(relayTestRuntime())
    if nil != runErr {
        t.Fatalf("run once: %v", runErr)
    }
    if 2 != published {
        t.Fatalf("expected both messages published, got %d", published)
    }
}

func TestRelay_RefreshesTheLeaseWithItsLockTtl(t *testing.T) {
    lock := &fakeLock{acquire: true}
    repository := &fakeRepository{due: []Pending{
        {Id: 1, TypeName: "string", Payload: []byte("a")},
        {Id: 2, TypeName: "string", Payload: []byte("b")},
    }}

    relay := NewRelay(repository, &fakeTransport{}, &stringCodec{}, RelayConfig{
        Locker: &fakeLocker{lock: lock},
    })
    relay.config.LockTtl = 2 * time.Nanosecond

    if _, runErr := relay.RunOnce(relayTestRuntime()); nil != runErr {
        t.Fatalf("run once: %v", runErr)
    }

    if 0 == len(lock.refreshTtls) {
        t.Fatal("expected the batch to refresh the lease")
    }

    for _, refreshTtl := range lock.refreshTtls {
        if bound.Of(2*time.Nanosecond) != refreshTtl {
            t.Fatalf("expected every refresh to carry the relay's lock ttl, got %v", lock.refreshTtls)
        }
    }
}

type cancellingRepository struct {
    fakeRepository
    cancel context.CancelFunc
}

func (instance *cancellingRepository) ClaimDueMessages(runtimeInstance containercontract.Runtime, options ClaimOptions) ([]Pending, error) {
    instance.cancel()

    return instance.fakeRepository.ClaimDueMessages(runtimeInstance, options)
}

func TestRelay_ReleasesLeaseOnAContextThatOutlivesCancellation(t *testing.T) {
    runContext, cancel := context.WithCancel(context.Background())
    defer cancel()

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    runtimeInstance := runtime.NewRun(runContext, serviceContainer.NewScope())

    lock := &fakeLock{acquire: true}
    repository := &cancellingRepository{
        fakeRepository: fakeRepository{due: []Pending{{Id: 1, TypeName: "string", Payload: []byte("a")}}},
        cancel:         cancel,
    }

    relay := NewRelay(repository, &fakeTransport{}, &stringCodec{}, RelayConfig{
        Locker: &fakeLocker{lock: lock},
    })

    if _, runErr := relay.RunOnce(runtimeInstance); nil != runErr {
        t.Fatalf("run once: %v", runErr)
    }

    if nil == runContext.Err() {
        t.Fatal("expected the fixture to have cancelled the run context")
    }

    if 1 != lock.releaseCalls {
        t.Fatalf("expected the lease to be released once, got %d", lock.releaseCalls)
    }

    if nil != lock.releaseContextErr {
        t.Fatalf("expected the release to run on a live context, got %v", lock.releaseContextErr)
    }

    if true == lock.releaseHasDeadline {
        t.Fatal("expected the release context to carry no deadline of the relay's, the locker bounding its own release")
    }
}

func TestRelay_ReportsAFailedLeaseRelease(t *testing.T) {
    logger := &recordingLogger{}

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    container.MustRegister[loggingcontract.Logger](
        serviceContainer,
        logging.ServiceLogger,
        func(resolver containercontract.Resolver) (loggingcontract.Logger, error) {
            return logger, nil
        },
        container.RegisterOptions{},
    )

    runtimeInstance := runtime.NewRun(context.Background(), serviceContainer.NewScope())

    lock := &fakeLock{acquire: true, releaseErr: errors.New("release script failed")}

    relay := NewRelay(&fakeRepository{due: []Pending{{Id: 1, TypeName: "string", Payload: []byte("a")}}}, &fakeTransport{}, &stringCodec{}, RelayConfig{
        Locker: &fakeLocker{lock: lock},
    })

    if _, runErr := relay.RunOnce(runtimeInstance); nil != runErr {
        t.Fatalf("run once: %v", runErr)
    }

    loggedMessages := logger.errorMessages()

    if 1 != len(loggedMessages) {
        t.Fatalf("expected exactly the release failure to be logged, got %v", loggedMessages)
    }

    if "outbox relay lease release failed" != loggedMessages[0] {
        t.Fatalf("expected the release failure to be logged, got %q", loggedMessages[0])
    }
}

func TestRelay_NextBackoffCapsAtMax(t *testing.T) {
    relay := NewRelay(&fakeRepository{}, &fakeTransport{}, &stringCodec{}, RelayConfig{
        Backoff: bound.Backoff{Initial: bound.Of(time.Second), Max: bound.Of(5 * time.Second), Factor: 2},
    })

    if time.Second != relay.nextBackoff(1) {
        t.Fatalf("expected first backoff to equal the initial, got %v", relay.nextBackoff(1))
    }

    if 5*time.Second != relay.nextBackoff(10) {
        t.Fatalf("expected backoff to cap at max, got %v", relay.nextBackoff(10))
    }
}

type failingCauseTransport struct {
    fakeTransport
    cause error
}

func (instance *failingCauseTransport) Send(_ containercontract.Runtime, _ messagebuscontract.Envelope) error {
    return exception.NewError("amqp publish failed", nil, instance.cause)
}

func TestRelay_DeadLetterRecordsTheCauseChainNotTheMessageAlone(t *testing.T) {
    repository := &fakeRepository{due: []Pending{{Id: 7, TypeName: "string", Payload: []byte("x"), Attempts: 0}}}
    transport := &failingCauseTransport{cause: errors.New("NO_ROUTE to queue welcome_email")}

    relay := NewRelay(repository, transport, &stringCodec{}, RelayConfig{
        MaxAttempts: bound.Of(1),
    })

    if _, runErr := relay.RunOnce(relayTestRuntime()); nil != runErr {
        t.Fatalf("run: %v", runErr)
    }

    if 1 != len(repository.calls) || "dead" != repository.calls[0].kind {
        t.Fatalf("expected the row dead-lettered, got %v", repository.calls)
    }

    stored := repository.calls[0].lastError
    if false == strings.Contains(stored, "amqp publish failed") || false == strings.Contains(stored, "NO_ROUTE to queue welcome_email") {
        t.Fatalf("expected last_error to carry the cause chain, not the message alone; got %q", stored)
    }
}

func TestStoredLastError_WritesANulAndAnInvalidByteAsTheReplacementCharacter(t *testing.T) {
    stored := storedLastError("send failed: ", fmt.Errorf("broker said a\x00b\xffc: %w", errors.New("inner\x00")))

    if false == utf8.ValidString(stored) || true == strings.ContainsRune(stored, 0) {
        t.Fatalf("expected valid utf-8 without a NUL, got %q", stored)
    }

    if false == strings.Contains(stored, "a\uFFFDb\uFFFDc") {
        t.Fatalf("expected each refused byte written as U+FFFD, got %q", stored)
    }
}

func TestStoredLastError_TruncatesOnARuneBoundary(t *testing.T) {
    prefix := strings.Repeat("a", maximumStoredErrorLength-1)

    rendered := storedLastError(prefix, errors.New("ăăăă"))

    if maximumStoredErrorLength < len(rendered) {
        t.Fatalf("expected the stored error capped at %d bytes, got %d", maximumStoredErrorLength, len(rendered))
    }

    if false == utf8.ValidString(rendered) {
        t.Fatalf("expected the cap to cut on a rune boundary, got invalid utf-8: %q", rendered)
    }
}

func TestRelay_AFailedResolutionWriteStillCarriesTheDeliveryFailure(t *testing.T) {
    markDeadErr := errors.New("update refused: read-only replica")
    repository := &fakeRepository{
        due:         []Pending{{Id: 8, TypeName: "string", Payload: []byte("x"), Attempts: 0}},
        markDeadErr: markDeadErr,
    }
    transport := &failingCauseTransport{cause: errors.New("NO_ROUTE to queue welcome_email")}

    relay := NewRelay(repository, transport, &stringCodec{}, RelayConfig{
        MaxAttempts: bound.Of(1),
    })

    _, runErr := relay.RunOnce(relayTestRuntime())

    if nil == runErr || false == errors.Is(runErr, markDeadErr) {
        t.Fatalf("expected the failed resolution write surfaced with its cause, got %v", runErr)
    }

    rendered := fmt.Sprintf("%v", exception.LogContext(runErr, exception.LogContextOptions{}))
    if false == strings.Contains(rendered, "NO_ROUTE to queue welcome_email") {
        t.Fatalf("expected the delivery failure to survive beside the write failure instead of being replaced by it; got %q", rendered)
    }
}

func TestNewRelay_RefusesAnAbsurdBatchSizeBeforeItReachesAnAllocation(t *testing.T) {
    for _, batchSize := range []int{maximumBatchSize + 1, 1 << 40} {
        expectPanicNamingField(t, "RelayConfig.BatchSize", func() {
            NewRelay(&fakeRepository{}, &fakeTransport{}, &stringCodec{}, RelayConfig{BatchSize: bound.Of(batchSize)})
        })
    }

    repository := &fakeRepository{}
    relay := NewRelay(repository, &fakeTransport{}, &stringCodec{}, RelayConfig{BatchSize: bound.Of(maximumBatchSize)})

    if _, runErr := relay.RunOnce(relayTestRuntime()); nil != runErr {
        t.Fatalf("run: %v", runErr)
    }

    if 1 != len(repository.claimLimits) || maximumBatchSize != repository.claimLimits[0] {
        t.Fatalf("expected the batch size at the maximum claimed whole, got %v", repository.claimLimits)
    }
}

func TestRelay_LeaseRefreshCadenceIsAnchoredAtAcquisitionNotAfterTheClaim(t *testing.T) {
    lock := &fakeLock{acquire: true}
    repository := &fakeRepository{
        due:        []Pending{{Id: 9, TypeName: "string", Payload: []byte("x"), Attempts: 0}},
        claimDelay: 70 * time.Millisecond,
    }

    relay := NewRelay(repository, &fakeTransport{}, &stringCodec{}, RelayConfig{
        Locker: &fakeLocker{acquire: true, lock: lock},
    })
    relay.config.LockTtl = 100 * time.Millisecond

    if _, runErr := relay.RunOnce(relayTestRuntime()); nil != runErr {
        t.Fatalf("run: %v", runErr)
    }

    if 0 == lock.refreshCalls {
        t.Fatal("expected the slow claim to count against the refresh cadence, so the first row refreshes the lease")
    }
}

type panickingCodec struct {
    payload string
    value   any
}

func (instance *panickingCodec) Encode(message any) (string, []byte, error) {
    return "string", []byte(message.(string)), nil
}

func (instance *panickingCodec) Decode(_ string, payload []byte) (any, error) {
    if instance.payload == string(payload) {
        panic(instance.value)
    }

    return string(payload), nil
}

type panickingTransport struct {
    fakeTransport
    value any
}

func (instance *panickingTransport) Send(_ containercontract.Runtime, _ messagebuscontract.Envelope) error {
    panic(instance.value)
}

func relayTestRuntimeWithLogger(logger loggingcontract.Logger) containercontract.Runtime {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    container.MustRegister[loggingcontract.Logger](
        serviceContainer,
        logging.ServiceLogger,
        func(resolver containercontract.Resolver) (loggingcontract.Logger, error) {
            return logger, nil
        },
        container.RegisterOptions{},
    )

    return runtime.NewRun(context.Background(), serviceContainer.NewScope())
}

func runOnceContained(t *testing.T, relay *Relay, runtimeInstance containercontract.Runtime) (published int, runErr error) {
    t.Helper()

    defer func() {
        if recovered := recover(); nil != recovered {
            t.Fatalf("expected the panic to be contained by the relay, it reached the caller: %v", recovered)
        }
    }()

    return relay.RunOnce(runtimeInstance)
}

func TestRelay_APanickingDecodeIsDeadLetteredAndTheBatchContinues(t *testing.T) {
    logger := &recordingLogger{}
    repository := &fakeRepository{due: []Pending{
        {Id: 1, TypeName: "string", Payload: []byte("a"), Attempts: 2},
        {Id: 2, TypeName: "string", Payload: []byte("b")},
    }}
    transport := &fakeTransport{}

    relay := NewRelay(repository, transport, &panickingCodec{payload: "a", value: errors.New("decode boom")}, RelayConfig{})

    published, runErr := runOnceContained(t, relay, relayTestRuntimeWithLogger(logger))
    if nil != runErr {
        t.Fatalf("run once: %v", runErr)
    }

    if 2 != len(repository.calls) || "dead" != repository.calls[0].kind || 1 != repository.calls[0].id || 2 != repository.calls[0].attempts {
        t.Fatalf("expected the panicking row dead-lettered with its attempts kept, got %v", repository.calls)
    }
    if false == strings.HasPrefix(repository.calls[0].lastError, "panic: decode: decode boom") {
        t.Fatalf("expected last_error to carry the panic, got %q", repository.calls[0].lastError)
    }
    if "sent" != repository.calls[1].kind || 2 != repository.calls[1].id || 1 != published {
        t.Fatalf("expected the batch to go on to the next row, got %v (published %d)", repository.calls, published)
    }

    records := logger.errorRecords()
    if 1 != len(records) || "outbox delivery panicked" != records[0].message {
        t.Fatalf("expected the contained panic logged once, got %v", records)
    }
    if "decode" != records[0].logContext["phase"] || int64(1) != records[0].logContext["id"] {
        t.Fatalf("expected the record to name the phase and the row, got %v", records[0].logContext)
    }
}

func TestRelay_APanickingSendIsChargedAsADeliveryFailure(t *testing.T) {
    logger := &recordingLogger{}
    repository := &fakeRepository{due: []Pending{
        {Id: 1, TypeName: "string", Payload: []byte("a")},
        {Id: 2, TypeName: "string", Payload: []byte("b")},
    }}

    relay := NewRelay(repository, &panickingTransport{value: errors.New("send boom")}, &stringCodec{}, RelayConfig{})

    published, runErr := runOnceContained(t, relay, relayTestRuntimeWithLogger(logger))
    if nil != runErr || 0 != published {
        t.Fatalf("expected a clean run with nothing published, got %d, %v", published, runErr)
    }

    if 2 != len(repository.calls) {
        t.Fatalf("expected both rows resolved, got %v", repository.calls)
    }
    if call := repository.calls[0]; "reschedule" != call.kind || 1 != call.attempts || false == strings.HasPrefix(call.lastError, "panic: send boom") {
        t.Fatalf("expected the first row rescheduled with one attempt and the panic in last_error, got %+v", call)
    }
    if call := repository.calls[1]; "reschedule" != call.kind || 2 != call.id || 0 != call.attempts {
        t.Fatalf("expected the batch-mate held with no attempt charged, got %+v", call)
    }

    records := logger.errorRecords()
    if 1 != len(records) || "send" != records[0].logContext["phase"] {
        t.Fatalf("expected the contained panic's record alone, naming the send phase, got %v", records)
    }
}

func TestRelay_ANonErrorPanicValueIsRecordedInLastError(t *testing.T) {
    repository := &fakeRepository{due: []Pending{{Id: 1, TypeName: "string", Payload: []byte("a")}}}

    relay := NewRelay(repository, &fakeTransport{}, &panickingCodec{payload: "a", value: "boom"}, RelayConfig{})

    if _, runErr := runOnceContained(t, relay, relayTestRuntimeWithLogger(&recordingLogger{})); nil != runErr {
        t.Fatalf("run once: %v", runErr)
    }

    if 1 != len(repository.calls) || "dead" != repository.calls[0].kind {
        t.Fatalf("expected the row dead-lettered, got %v", repository.calls)
    }
    if false == strings.Contains(repository.calls[0].lastError, "boom") {
        t.Fatalf("expected the panic value in last_error, got %q", repository.calls[0].lastError)
    }
}

func TestRelay_AContainedPanicRecordCarriesTheStack(t *testing.T) {
    logger := &recordingLogger{}
    repository := &fakeRepository{due: []Pending{{Id: 1, TypeName: "string", Payload: []byte("a")}}}

    relay := NewRelay(repository, &fakeTransport{}, &panickingCodec{payload: "a", value: errors.New("decode boom")}, RelayConfig{})

    if _, runErr := runOnceContained(t, relay, relayTestRuntimeWithLogger(logger)); nil != runErr {
        t.Fatalf("run once: %v", runErr)
    }

    records := logger.errorRecords()
    if 1 != len(records) {
        t.Fatalf("expected one record of the contained panic, got %v", records)
    }

    panicStack, _ := records[0].logContext["panicStack"].(string)
    if false == strings.Contains(panicStack, "panickingCodec") {
        t.Fatalf("expected the record to carry the stack the panic was raised on, got %q", panicStack)
    }

    if true == strings.Contains(repository.calls[0].lastError, "goroutine") {
        t.Fatalf("expected the stack kept out of last_error, got %q", repository.calls[0].lastError)
    }
}

type contextRecordingRepository struct {
    fakeRepository
    markSentContextErr error
}

func (instance *contextRecordingRepository) MarkSent(runtimeInstance containercontract.Runtime, id int64, claimToken string, options MarkSentOptions) error {
    instance.markSentContextErr = runtimeInstance.Context().Err()

    return instance.fakeRepository.MarkSent(runtimeInstance, id, claimToken, options)
}

type cancellingTransport struct {
    fakeTransport
    cancel context.CancelFunc
}

func (instance *cancellingTransport) Send(runtimeInstance containercontract.Runtime, envelope messagebuscontract.Envelope) error {
    instance.cancel()

    return instance.fakeTransport.Send(runtimeInstance, envelope)
}

func TestRelay_ASuccessfulSendIsMarkedSentThoughTheRunContextWasCancelled(t *testing.T) {
    runContext, cancel := context.WithCancel(context.Background())
    defer cancel()

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    runtimeInstance := runtime.NewRun(runContext, serviceContainer.NewScope())

    repository := &contextRecordingRepository{fakeRepository: fakeRepository{due: []Pending{{Id: 1, TypeName: "string", Payload: []byte("a")}}}}

    relay := NewRelay(repository, &cancellingTransport{cancel: cancel}, &stringCodec{}, RelayConfig{})

    _, _ = relay.RunOnce(runtimeInstance)

    if 1 != len(repository.calls) || "sent" != repository.calls[0].kind {
        t.Fatalf("expected the row marked sent, got %v", repository.calls)
    }

    if nil != repository.markSentContextErr {
        t.Fatalf("expected the mark written on a context the run's cancellation does not reach, got %v", repository.markSentContextErr)
    }
}

func TestRelay_ADeadLetterIsJournaledOnceWithItsStoredError(t *testing.T) {
    logger := &recordingLogger{}
    repository := &fakeRepository{due: []Pending{{Id: 7, TypeName: "string", Payload: []byte("a"), Attempts: 3}}}

    relay := NewRelay(repository, &fakeTransport{}, &stringCodec{failDecode: true}, RelayConfig{})

    if _, runErr := relay.RunOnce(relayTestRuntimeWithLogger(logger)); nil != runErr {
        t.Fatalf("run once: %v", runErr)
    }

    warnings := make([]logRecord, 0)
    for _, record := range logger.records {
        if loggingcontract.LevelWarning == record.level {
            warnings = append(warnings, record)
        }
    }

    if 1 != len(warnings) || "outbox message dead-lettered" != warnings[0].message {
        t.Fatalf("expected one dead-letter warning, got %v", warnings)
    }

    if int64(7) != warnings[0].logContext["id"] || "string" != warnings[0].logContext["type"] || 3 != warnings[0].logContext["attempts"] || false == strings.Contains(fmt.Sprintf("%v", warnings[0].logContext["lastError"]), "undecodable") {
        t.Fatalf("expected the warning to name the row and its stored error, got %v", warnings[0].logContext)
    }
}

type panickingErrorLogger struct {
    recordingLogger
}

func (instance *panickingErrorLogger) Error(message string, logContext loggingcontract.Context) {
    panic("the logger panicked")
}

func TestRelay_AContainedPanicWhoseLoggerPanicsIsStillDeadLetteredAndTheBatchContinues(t *testing.T) {
    repository := &fakeRepository{due: []Pending{
        {Id: 1, TypeName: "string", Payload: []byte("a")},
        {Id: 2, TypeName: "string", Payload: []byte("b")},
    }}

    relay := NewRelay(repository, &fakeTransport{}, &panickingCodec{payload: "a", value: errors.New("decode boom")}, RelayConfig{})

    if _, runErr := runOnceContained(t, relay, relayTestRuntimeWithLogger(&panickingErrorLogger{})); nil != runErr {
        t.Fatalf("run once: %v", runErr)
    }

    if 2 != len(repository.calls) || "dead" != repository.calls[0].kind || "sent" != repository.calls[1].kind {
        t.Fatalf("expected the panicking row dead-lettered and the batch to go on, got %v", repository.calls)
    }
}

type refusingAfterTransport struct {
    fakeTransport
    okSends  int
    attempts int
}

func (instance *refusingAfterTransport) Send(runtimeInstance containercontract.Runtime, envelope messagebuscontract.Envelope) error {
    instance.attempts++
    if instance.attempts > instance.okSends {
        return errors.New("broker unreachable")
    }

    return instance.fakeTransport.Send(runtimeInstance, envelope)
}

func TestRelay_AFailedSendEndsTheBatchAndHoldsTheUnreachedRowsUncharged(t *testing.T) {
    repository := &fakeRepository{due: []Pending{
        {Id: 1, TypeName: "string", Payload: []byte("a")},
        {Id: 2, TypeName: "string", Payload: []byte("b"), Attempts: 3},
        {Id: 3, TypeName: "string", Payload: []byte("c"), Attempts: 5},
        {Id: 4, TypeName: "string", Payload: []byte("d")},
    }}
    transport := &refusingAfterTransport{okSends: 1}

    relay := NewRelay(repository, transport, &stringCodec{}, RelayConfig{})

    before := time.Now()
    published, runErr := relay.RunOnce(relayTestRuntime())
    if nil != runErr || 1 != published {
        t.Fatalf("expected a clean run with the first row published, got %d, %v", published, runErr)
    }

    if 2 != transport.attempts {
        t.Fatalf("expected the transport tried up to the failed send and no further, got %d sends", transport.attempts)
    }

    if 4 != len(repository.calls) || "sent" != repository.calls[0].kind {
        t.Fatalf("expected the first row sent and the three others resolved, got %+v", repository.calls)
    }

    if call := repository.calls[1]; "reschedule" != call.kind || 2 != call.id || 4 != call.attempts || "broker unreachable" != call.lastError {
        t.Fatalf("expected the failed row charged one attempt with the cause in last_error, got %+v", call)
    }

    if wait := repository.calls[1].availableAt.Sub(before); wait < relay.nextBackoff(4) || wait > relay.nextBackoff(4)+time.Minute {
        t.Fatalf("expected the failed row tried again after its fourth backoff, got %v", wait)
    }

    for index, want := range []Pending{repository.due[2], repository.due[3]} {
        call := repository.calls[2+index]
        if "reschedule" != call.kind || want.Id != call.id || want.Attempts != call.attempts {
            t.Fatalf("expected row %d held with its attempts unchanged at %d, got %+v", want.Id, want.Attempts, call)
        }

        if "held behind outbox row 2, whose send failed: broker unreachable" != call.lastError {
            t.Fatalf("expected the held row's last_error to name the row that held it, got %q", call.lastError)
        }

        if false == call.availableAt.Equal(repository.calls[1].availableAt) {
            t.Fatalf("expected the held row available again with the failed row, at %v, got %v", repository.calls[1].availableAt, call.availableAt)
        }

        if 0 != want.DeliveryAttempts {
            t.Fatalf("expected the held row %d charged no delivery attempt, got %d", want.Id, want.DeliveryAttempts)
        }
    }
}

func TestRelay_AFailedSendThatDeadLettersItsRowStillEndsTheBatch(t *testing.T) {
    repository := &fakeRepository{due: []Pending{
        {Id: 1, TypeName: "string", Payload: []byte("a"), Attempts: 1},
        {Id: 2, TypeName: "string", Payload: []byte("b")},
    }}
    logger := &recordingLogger{}

    relay := NewRelay(repository, &fakeTransport{fail: true}, &stringCodec{}, RelayConfig{MaxAttempts: bound.Of(2)})

    if _, runErr := relay.RunOnce(relayTestRuntimeWithLogger(logger)); nil != runErr {
        t.Fatalf("run once: %v", runErr)
    }

    if 2 != len(repository.calls) || "dead" != repository.calls[0].kind || "reschedule" != repository.calls[1].kind || 0 != repository.calls[1].attempts {
        t.Fatalf("expected the failed row dead-lettered and its batch-mate held uncharged, got %+v", repository.calls)
    }

    records := logger.errorRecords()
    if 1 != len(records) || "outbox message send failed" != records[0].message || true != records[0].logContext["deadLettered"] {
        t.Fatalf("expected one send-failure record marking the row dead-lettered, got %v", records)
    }
}

func TestRelay_AFailedSendIsReportedOncePerPass(t *testing.T) {
    repository := &fakeRepository{due: []Pending{
        {Id: 7, TypeName: "string", Payload: []byte("a"), Attempts: 2},
        {Id: 8, TypeName: "string", Payload: []byte("b")},
        {Id: 9, TypeName: "string", Payload: []byte("c")},
    }}
    logger := &recordingLogger{}

    relay := NewRelay(repository, &fakeTransport{fail: true}, &stringCodec{}, RelayConfig{})

    if _, runErr := relay.RunOnce(relayTestRuntimeWithLogger(logger)); nil != runErr {
        t.Fatalf("run once: %v", runErr)
    }

    records := logger.errorRecords()
    if 1 != len(records) || "outbox message send failed" != records[0].message {
        t.Fatalf("expected exactly one send-failure record, got %v", records)
    }

    logContext := records[0].logContext
    if int64(7) != logContext["id"] || "string" != logContext["type"] || 3 != logContext["attempts"] || relayMaxAttemptsRule.Default != logContext["maxAttempts"] {
        t.Fatalf("expected the record to name row 7, its type and its third attempt of %d, got %v", relayMaxAttemptsRule.Default, logContext)
    }

    if _, hasAvailableAt := logContext["availableAt"].(time.Time); false == hasAvailableAt {
        t.Fatalf("expected the record to carry when the row is tried again, got %v", logContext)
    }

    if false == strings.Contains(fmt.Sprint(logContext), "send failed") {
        t.Fatalf("expected the record to carry the transport's cause, got %v", logContext)
    }
}

type recordRefusingRepository struct {
    fakeRepository
    refusedId int64
}

func (instance *recordRefusingRepository) RecordDeliveryAttempt(runtimeInstance containercontract.Runtime, id int64, claimToken string, options RecordDeliveryAttemptOptions) (RecordDeliveryAttemptResult, error) {
    if id == instance.refusedId {
        return RecordDeliveryAttemptResult{}, errors.New("database unreachable")
    }

    return instance.fakeRepository.RecordDeliveryAttempt(runtimeInstance, id, claimToken, options)
}

type cancellingRescheduleRepository struct {
    fakeRepository
    cancelAtId int64
    cancel     context.CancelFunc
}

func (instance *cancellingRescheduleRepository) Reschedule(runtimeInstance containercontract.Runtime, id int64, claimToken string, options RescheduleOptions) error {
    if id == instance.cancelAtId {
        instance.cancel()
    }

    return instance.fakeRepository.Reschedule(runtimeInstance, id, claimToken, options)
}

type rescheduleRefusingRepository struct {
    fakeRepository
    refusedId int64
}

func (instance *rescheduleRefusingRepository) Reschedule(runtimeInstance containercontract.Runtime, id int64, claimToken string, options RescheduleOptions) error {
    if id == instance.refusedId {
        instance.calls = append(instance.calls, repoCall{kind: "refused", id: id})

        return errors.New("database unreachable")
    }

    return instance.fakeRepository.Reschedule(runtimeInstance, id, claimToken, options)
}

func TestRelay_AFailedHoldWriteEndsTheRun(t *testing.T) {
    repository := &rescheduleRefusingRepository{
        fakeRepository: fakeRepository{due: []Pending{
            {Id: 1, TypeName: "string", Payload: []byte("a")},
            {Id: 2, TypeName: "string", Payload: []byte("b")},
            {Id: 3, TypeName: "string", Payload: []byte("c")},
        }},
        refusedId: 2,
    }

    relay := NewRelay(repository, &fakeTransport{fail: true}, &stringCodec{}, RelayConfig{})

    _, runErr := relay.RunOnce(relayTestRuntime())
    if nil == runErr || false == strings.Contains(fmt.Sprint(exception.BuildCauseChain(runErr, 8)), "database unreachable") {
        t.Fatalf("expected the failed hold write reported, got %v", runErr)
    }

    if 2 != len(repository.calls) || "reschedule" != repository.calls[0].kind || "refused" != repository.calls[1].kind {
        t.Fatalf("expected the failed row rescheduled, the hold refused at row 2 and row 3 left claimed, got %+v", repository.calls)
    }

    logContext := exception.LogContext(runErr, exception.LogContextOptions{})
    if false == strings.Contains(runErr.Error(), "hold write failed") || int64(1) != logContext["failedId"] || int64(2) != logContext["heldId"] {
        t.Fatalf("expected the failure framed as a hold write naming the failed and the held row, got %v %v", runErr, logContext)
    }
}

func TestRelay_AFailedSendWhoseResolutionFailsWritesNoSendFailureRecord(t *testing.T) {
    for _, scenario := range []struct {
        name        string
        repository  *fakeRepository
        maxAttempts bound.Count
    }{
        {name: "reschedule", repository: &fakeRepository{rescheduleErr: errors.New("database unreachable")}},
        {name: "dead", repository: &fakeRepository{markDeadErr: errors.New("database unreachable")}, maxAttempts: bound.Of(1)},
    } {
        t.Run(scenario.name, func(t *testing.T) {
            scenario.repository.due = []Pending{{Id: 1, TypeName: "string", Payload: []byte("a")}}
            logger := &recordingLogger{}

            relay := NewRelay(scenario.repository, &fakeTransport{fail: true}, &stringCodec{}, RelayConfig{MaxAttempts: scenario.maxAttempts})

            if _, runErr := relay.RunOnce(relayTestRuntimeWithLogger(logger)); nil == runErr {
                t.Fatal("expected the failed resolution write reported")
            }

            for _, record := range logger.records {
                if "outbox message send failed" == record.message {
                    t.Fatalf("expected no send-failure record for a row whose resolution failed, got %v", record)
                }
            }
        })
    }
}

func TestRelay_ALostLeaseIsReportedAfterABatchAFailedSendEnded(t *testing.T) {
    refreshFailure := errors.New("lease lost")

    lock := &fakeLock{acquire: true, refreshErr: refreshFailure}
    repository := &fakeRepository{due: []Pending{
        {Id: 1, TypeName: "string", Payload: []byte("a")},
        {Id: 2, TypeName: "string", Payload: []byte("b")},
    }}

    relay := NewRelay(repository, &fakeTransport{fail: true}, &stringCodec{}, RelayConfig{
        Locker: &fakeLocker{lock: lock},
    })
    relay.config.LockTtl = 2 * time.Nanosecond

    _, runErr := relay.RunOnce(relayTestRuntime())
    if false == errors.Is(runErr, refreshFailure) {
        t.Fatalf("expected the refresh failure reported after the batch, got %v", runErr)
    }

    if 2 != len(repository.calls) {
        t.Fatalf("expected the failed row rescheduled and its batch-mate held, got %+v", repository.calls)
    }
}

func TestRelay_AFailedHoldWriteAfterALostLeaseCarriesTheRefreshFailure(t *testing.T) {
    lock := &fakeLock{acquire: true, refreshErr: errors.New("lease lost")}
    repository := &rescheduleRefusingRepository{
        fakeRepository: fakeRepository{due: []Pending{
            {Id: 1, TypeName: "string", Payload: []byte("a")},
            {Id: 2, TypeName: "string", Payload: []byte("b")},
        }},
        refusedId: 2,
    }

    relay := NewRelay(repository, &fakeTransport{fail: true}, &stringCodec{}, RelayConfig{
        Locker: &fakeLocker{lock: lock},
    })
    relay.config.LockTtl = 2 * time.Nanosecond

    _, runErr := relay.RunOnce(relayTestRuntime())
    if nil == runErr || false == strings.Contains(runErr.Error(), "lease refresh had already failed") {
        t.Fatalf("expected the hold failure reported as a batch failure after a lost lease, got %v", runErr)
    }

    if "lease lost" != exception.LogContext(runErr, exception.LogContextOptions{})["refreshError"] {
        t.Fatalf("expected the refresh failure in the context, got %v", exception.LogContext(runErr, exception.LogContextOptions{}))
    }
}

type deadlineRecordingRepository struct {
    fakeRepository
    deadlines []time.Duration
}

func (instance *deadlineRecordingRepository) Reschedule(runtimeInstance containercontract.Runtime, id int64, claimToken string, options RescheduleOptions) error {
    deadline, hasDeadline := runtimeInstance.Context().Deadline()
    if false == hasDeadline {
        instance.deadlines = append(instance.deadlines, -1)
    } else {
        instance.deadlines = append(instance.deadlines, time.Until(deadline))
    }

    return instance.fakeRepository.Reschedule(runtimeInstance, id, claimToken, options)
}

func TestRelay_ReleasesTheLeaseWithNoDeadlineOfItsOwn(t *testing.T) {
    lock := &fakeLock{acquire: true}

    relay := NewRelay(&fakeRepository{}, &fakeTransport{}, &stringCodec{}, RelayConfig{Locker: &fakeLocker{acquire: true, lock: lock}})

    if _, runErr := relay.RunOnce(relayTestRuntime()); nil != runErr {
        t.Fatalf("run once: %v", runErr)
    }

    if 1 != lock.releaseCalls || true == lock.releaseHasDeadline {
        t.Fatalf("expected one release under no deadline of the relay's, the locker bounding its own, got %d calls, deadline %v", lock.releaseCalls, lock.releaseHasDeadline)
    }
}

func TestRelay_AGivenResolutionTimeoutBoundsEveryResolutionWrite(t *testing.T) {
    repository := &deadlineRecordingRepository{fakeRepository: fakeRepository{due: []Pending{{Id: 1, TypeName: "string", Payload: []byte("a")}}}}

    relay := NewRelay(repository, &fakeTransport{fail: true}, &stringCodec{}, RelayConfig{ResolutionTimeout: bound.Of(50 * time.Millisecond)})

    if _, runErr := relay.RunOnce(relayTestRuntime()); nil != runErr {
        t.Fatalf("run once: %v", runErr)
    }

    if 1 != len(repository.deadlines) || 0 >= repository.deadlines[0] || 50*time.Millisecond < repository.deadlines[0] {
        t.Fatalf("expected the reschedule bounded by the given 50ms, got %v", repository.deadlines)
    }
}

func TestRelay_AHoldWriteRunsOnABoundedContextOfItsOwn(t *testing.T) {
    repository := &deadlineRecordingRepository{fakeRepository: fakeRepository{due: []Pending{
        {Id: 1, TypeName: "string", Payload: []byte("a")},
        {Id: 2, TypeName: "string", Payload: []byte("b")},
        {Id: 3, TypeName: "string", Payload: []byte("c")},
    }}}

    relay := NewRelay(repository, &fakeTransport{fail: true}, &stringCodec{}, RelayConfig{})

    if _, runErr := relay.RunOnce(relayTestRuntime()); nil != runErr {
        t.Fatalf("run once: %v", runErr)
    }

    if 3 != len(repository.deadlines) {
        t.Fatalf("expected the failed row's reschedule and two hold writes, got %v", repository.deadlines)
    }

    for index, remaining := range repository.deadlines {
        if 0 >= remaining || relayResolutionTimeoutRule.Default < remaining {
            t.Fatalf("expected write %d bounded by the resolution timeout, got %v", index, remaining)
        }
    }
}

type cancellingRefusingTransport struct {
    fakeTransport
    cancel     context.CancelFunc
    marked     bool
    afterSends int
}

func (instance *cancellingRefusingTransport) Send(_ containercontract.Runtime, _ messagebuscontract.Envelope) error {
    if 0 < instance.afterSends {
        instance.afterSends--

        return exception.MarkInfrastructureFailure(errors.New("broker unreachable"))
    }

    instance.cancel()

    if true == instance.marked {
        return exception.MarkInfrastructureFailure(errors.New("broker unreachable"))
    }

    return errors.New("broker unreachable")
}

func TestRelay_ACancelledRunStopsHandingRowsBack(t *testing.T) {
    repository := &fakeRepository{due: []Pending{
        {Id: 1, TypeName: "string", Payload: []byte("a")},
        {Id: 2, TypeName: "string", Payload: []byte("b")},
        {Id: 3, TypeName: "string", Payload: []byte("c")},
    }}

    runContext, cancel := context.WithCancel(context.Background())
    defer cancel()

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    runtimeInstance := runtime.NewRun(runContext, serviceContainer.NewScope())

    relay := NewRelay(repository, &cancellingRefusingTransport{cancel: cancel}, &stringCodec{}, RelayConfig{})

    _, runErr := relay.RunOnce(runtimeInstance)
    if false == errors.Is(runErr, context.Canceled) {
        t.Fatalf("expected the cancellation reported, got %v", runErr)
    }

    if 1 != len(repository.calls) || 1 != repository.calls[0].id || "reschedule" != repository.calls[0].kind || 0 != repository.calls[0].attempts {
        t.Fatalf("expected the cut row handed back with its attempts unchanged and no row held, got %+v", repository.calls)
    }
}

func TestRelay_AMarkedSendCutByTheRunIsDueAtOnceAndCountsNoOutage(t *testing.T) {
    for name, testCase := range map[string]struct {
        due []Pending
    }{
        "alone in its batch": {due: []Pending{{Id: 1, TypeName: "string", Payload: []byte("a"), Attempts: 2}}},
        "with a row behind":  {due: []Pending{{Id: 1, TypeName: "string", Payload: []byte("a"), Attempts: 2}, {Id: 2, TypeName: "string", Payload: []byte("b")}}},
    } {
        t.Run(name, func(t *testing.T) {
            repository := &fakeRepository{due: testCase.due}
            logger := &recordingLogger{}

            runContext, cancel := context.WithCancel(context.Background())
            defer cancel()

            serviceContainer := container.NewContainer(container.ContainerConfig{})
            container.MustRegister[loggingcontract.Logger](serviceContainer, logging.ServiceLogger, func(resolver containercontract.Resolver) (loggingcontract.Logger, error) {
                return logger, nil
            }, container.RegisterOptions{})
            runtimeInstance := runtime.NewRun(runContext, serviceContainer.NewScope())

            relay := NewRelay(repository, &cancellingRefusingTransport{cancel: cancel, marked: true}, &stringCodec{}, RelayConfig{})

            before := time.Now()
            _, runErr := relay.RunOnce(runtimeInstance)
            if false == errors.Is(runErr, context.Canceled) {
                t.Fatalf("expected the cut reported as the run's error, got %v", runErr)
            }

            if 1 != len(repository.calls) || "reschedule" != repository.calls[0].kind || 2 != repository.calls[0].attempts || time.Second < repository.calls[0].availableAt.Sub(before) {
                t.Fatalf("expected the cut row due at once with its attempts unchanged, got %+v", repository.calls)
            }

            if 1 != repository.due[0].DeliveryAttempts {
                t.Fatalf("expected the cut row's delivery attempt kept, got %d", repository.due[0].DeliveryAttempts)
            }

            if 0 != relay.outagePasses.Load() || 0 != len(logger.errorRecords()) {
                t.Fatalf("expected no outage counted or recorded, got %d passes and %+v", relay.outagePasses.Load(), logger.errorRecords())
            }
        })
    }
}

func TestRelay_AProbeCutByTheRunHandsTheMarkedRowBackDueAtOnce(t *testing.T) {
    repository := &fakeRepository{due: []Pending{
        {Id: 1, TypeName: "string", Payload: []byte("a"), Attempts: 1},
        {Id: 2, TypeName: "string", Payload: []byte("b")},
    }}
    logger := &recordingLogger{}

    runContext, cancel := context.WithCancel(context.Background())
    defer cancel()

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    container.MustRegister[loggingcontract.Logger](serviceContainer, logging.ServiceLogger, func(resolver containercontract.Resolver) (loggingcontract.Logger, error) {
        return logger, nil
    }, container.RegisterOptions{})
    runtimeInstance := runtime.NewRun(runContext, serviceContainer.NewScope())

    relay := NewRelay(repository, &cancellingRefusingTransport{cancel: cancel, afterSends: 1}, &stringCodec{}, RelayConfig{})

    before := time.Now()
    _, runErr := relay.RunOnce(runtimeInstance)
    if false == errors.Is(runErr, context.Canceled) {
        t.Fatalf("expected the cut reported, got %v", runErr)
    }

    if 2 != len(repository.calls) || 2 != repository.calls[0].id || 1 != repository.calls[1].id || "reschedule" != repository.calls[1].kind || 1 != repository.calls[1].attempts || time.Second < repository.calls[1].availableAt.Sub(before) {
        t.Fatalf("expected the probe and the marked row both handed back due at once, attempts unchanged, got %+v", repository.calls)
    }

    if 0 != relay.outagePasses.Load() || 0 != len(logger.errorRecords()) {
        t.Fatalf("expected no outage counted or recorded on a cut probe, got %d passes and %+v", relay.outagePasses.Load(), logger.errorRecords())
    }
}

func TestRelay_APanickingSendUnderACancelledRunIsCharged(t *testing.T) {
    repository := &fakeRepository{due: []Pending{{Id: 1, TypeName: "string", Payload: []byte("a")}}}

    runContext, cancel := context.WithCancel(context.Background())
    cancel()

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    runtimeInstance := runtime.NewRun(runContext, serviceContainer.NewScope())

    relay := NewRelay(repository, &panickingTransport{value: errors.New("boom")}, &stringCodec{}, RelayConfig{})
    relay.RunOnce(runtimeInstance)

    if 1 != len(repository.calls) || "reschedule" != repository.calls[0].kind || 1 != repository.calls[0].attempts {
        t.Fatalf("expected a send panic charged an attempt even under a cancelled run, got %+v", repository.calls)
    }
}

func TestRelay_ARowHeldBehindADeadLetteredSendWaitsTheBackoffItWouldHaveHad(t *testing.T) {
    repository := &fakeRepository{due: []Pending{
        {Id: 1, TypeName: "string", Payload: []byte("a"), Attempts: 1},
        {Id: 2, TypeName: "string", Payload: []byte("b")},
    }}

    relay := NewRelay(repository, &fakeTransport{fail: true}, &stringCodec{}, RelayConfig{MaxAttempts: bound.Of(2)})

    before := time.Now()
    if _, runErr := relay.RunOnce(relayTestRuntime()); nil != runErr {
        t.Fatalf("run once: %v", runErr)
    }

    if 2 != len(repository.calls) || "reschedule" != repository.calls[1].kind {
        t.Fatalf("expected the batch-mate held, got %+v", repository.calls)
    }

    if wait := repository.calls[1].availableAt.Sub(before); wait < relay.nextBackoff(2) || wait > relay.nextBackoff(2)+time.Minute {
        t.Fatalf("expected the batch-mate held for the dead row's second backoff, got %v", wait)
    }
}

func TestRelay_TheHoldKeepsTheLease(t *testing.T) {
    lock := &fakeLock{acquire: true}
    repository := &fakeRepository{due: []Pending{
        {Id: 1, TypeName: "string", Payload: []byte("a")},
        {Id: 2, TypeName: "string", Payload: []byte("b")},
        {Id: 3, TypeName: "string", Payload: []byte("c")},
    }}

    relay := NewRelay(repository, &fakeTransport{fail: true}, &stringCodec{}, RelayConfig{
        Locker: &fakeLocker{lock: lock},
    })
    relay.config.LockTtl = 2 * time.Nanosecond

    if _, runErr := relay.RunOnce(relayTestRuntime()); nil != runErr {
        t.Fatalf("run once: %v", runErr)
    }

    if 3 != lock.refreshCalls {
        t.Fatalf("expected a refresh before the failed row and before each of the two rows handed back, got %d", lock.refreshCalls)
    }
}

func TestRelay_HandsTheLockerItsLockTtl(t *testing.T) {
    for _, testCase := range []struct {
        name    string
        lockTtl bound.Duration
        wanted  time.Duration
    }{
        {"left out, the 30s default", bound.Duration{}, 30 * time.Second},
        {"set", bound.Of(45 * time.Second), 45 * time.Second},
    } {
        t.Run(testCase.name, func(t *testing.T) {
            locker := &fakeLocker{acquire: false}

            relay := NewRelay(&fakeRepository{}, &fakeTransport{}, &stringCodec{}, RelayConfig{
                Locker:  locker,
                LockTtl: testCase.lockTtl,
            })

            _, _ = relay.RunOnce(relayTestRuntime())

            if 1 != len(locker.ttls) {
                t.Fatalf("expected one lock to be created, got %d", len(locker.ttls))
            }

            if ttl, isSet := locker.ttls[0].Value(); false == isSet || testCase.wanted != ttl {
                t.Fatalf("expected the locker to be handed %s, got %s", testCase.wanted, locker.ttls[0])
            }
        })
    }
}

func TestRelay_AnUnreachableTransportHandsBackTheRowAndItsProbeUncharged(t *testing.T) {
    repository := &fakeRepository{due: []Pending{
        {Id: 7, TypeName: "string", Payload: []byte("x"), Attempts: 3},
        {Id: 8, TypeName: "string", Payload: []byte("y"), Attempts: 0},
        {Id: 9, TypeName: "string", Payload: []byte("z"), Attempts: 1},
    }}
    transport := &fakeTransport{unavailable: true}
    logger := &recordingLogger{}

    relay := NewRelay(repository, transport, &stringCodec{}, RelayConfig{MaxAttempts: bound.Of(4)})

    before := time.Now()
    published, _ := relay.RunOnce(relayTestRuntimeWithLogger(logger))
    if 0 != published {
        t.Fatalf("expected nothing published, got %d", published)
    }

    if 3 != len(repository.calls) || "uncharged" != repository.calls[0].kind || 7 != repository.calls[0].id || "uncharged" != repository.calls[1].kind || 8 != repository.calls[1].id {
        t.Fatalf("expected the failed row and its probe handed back uncharged, got %+v", repository.calls)
    }

    if "reschedule" != repository.calls[2].kind || 9 != repository.calls[2].id || 1 != repository.calls[2].attempts {
        t.Fatalf("expected the unreached row held with its attempts unchanged, got %+v", repository.calls[2])
    }

    if 0 != repository.due[0].DeliveryAttempts || 0 != repository.due[1].DeliveryAttempts {
        t.Fatalf("expected the claims' delivery attempts taken back, got %d and %d", repository.due[0].DeliveryAttempts, repository.due[1].DeliveryAttempts)
    }

    for _, call := range repository.calls {
        if waited := call.availableAt.Sub(before); 14*time.Second > waited || 16*time.Second < waited {
            t.Fatalf("expected every row due after the default 15s, got %v for %d", waited, call.id)
        }
    }

    if records := logger.errorRecords(); 1 != len(records) || true != records[0].logContext["transportUnavailable"] {
        t.Fatalf("expected one ERROR record for the outage, got %+v", records)
    }
}

func TestRelay_AMessageTheBrokerRefusesWhileItAnswersTheNextIsCharged(t *testing.T) {
    repository := &fakeRepository{due: []Pending{
        {Id: 7, TypeName: "string", Payload: []byte("oversize"), Attempts: 3},
        {Id: 8, TypeName: "string", Payload: []byte("y"), Attempts: 0},
        {Id: 9, TypeName: "string", Payload: []byte("z"), Attempts: 0},
    }}
    transport := &fakeTransport{unavailableFor: map[any]bool{"oversize": true}}

    relay := NewRelay(repository, transport, &stringCodec{}, RelayConfig{MaxAttempts: bound.Of(4)})

    published, runErr := relay.RunOnce(relayTestRuntime())
    if nil != runErr || 1 != published {
        t.Fatalf("expected the probe alone delivered, got %d, %v", published, runErr)
    }

    if 3 != len(repository.calls) || "sent" != repository.calls[0].kind || 8 != repository.calls[0].id || "dead" != repository.calls[1].kind || 7 != repository.calls[1].id || 4 != repository.calls[1].attempts || "reschedule" != repository.calls[2].kind || 9 != repository.calls[2].id || 0 != repository.calls[2].attempts {
        t.Fatalf("expected the probe sent, the refused row charged to its cap and the row after the probe held, got %+v", repository.calls)
    }
}

func TestRelay_AProbeDeliveredPastAMarkedFailureHoldsTheRowsAfterItBehindTheFailedRow(t *testing.T) {
    repository := &fakeRepository{due: []Pending{
        {Id: 7, TypeName: "string", Payload: []byte("oversize"), Attempts: 0},
        {Id: 8, TypeName: "string", Payload: []byte("y"), Attempts: 0},
        {Id: 9, TypeName: "string", Payload: []byte("z"), Attempts: 0},
        {Id: 10, TypeName: "string", Payload: []byte("w"), Attempts: 2},
    }}
    transport := &fakeTransport{unavailableFor: map[any]bool{"oversize": true}}

    relay := NewRelay(repository, transport, &stringCodec{}, RelayConfig{MaxAttempts: bound.Of(4)})

    published, runErr := relay.RunOnce(relayTestRuntime())
    if nil != runErr || 1 != published {
        t.Fatalf("expected the probe alone delivered, got %d, %v", published, runErr)
    }

    if false == reflect.DeepEqual([]any{"y"}, transport.sent) {
        t.Fatalf("expected no row past the probe sent ahead of the failed row, got %v", transport.sent)
    }

    if 4 != len(repository.calls) || "sent" != repository.calls[0].kind || 8 != repository.calls[0].id || "reschedule" != repository.calls[1].kind || 7 != repository.calls[1].id || 1 != repository.calls[1].attempts {
        t.Fatalf("expected the probe sent and the failed row charged one attempt, got %+v", repository.calls)
    }

    for _, held := range repository.calls[2:] {
        if "reschedule" != held.kind || false == held.availableAt.Equal(repository.calls[1].availableAt) || false == strings.HasPrefix(held.lastError, "held behind outbox row 7") {
            t.Fatalf("expected every row after the probe held until the failed row is due again, got %+v", repository.calls)
        }
    }

    if 9 != repository.calls[2].id || 0 != repository.calls[2].attempts || 10 != repository.calls[3].id || 2 != repository.calls[3].attempts {
        t.Fatalf("expected the held rows uncharged, in order, got %+v", repository.calls)
    }
}

func TestRelay_AMarkedFailureWhoseProbeTheBrokerRefusesIsChargedAsTheMessages(t *testing.T) {
    repository := &fakeRepository{due: []Pending{
        {Id: 7, TypeName: "string", Payload: []byte("oversize"), Attempts: 0},
        {Id: 8, TypeName: "string", Payload: []byte("refused"), Attempts: 0},
        {Id: 9, TypeName: "string", Payload: []byte("z"), Attempts: 0},
    }}
    transport := &fakeTransport{unavailableFor: map[any]bool{"oversize": true}, failFor: map[any]bool{"refused": true}}
    logger := &recordingLogger{}

    relay := NewRelay(repository, transport, &stringCodec{}, RelayConfig{MaxAttempts: bound.Of(4)})

    published, runErr := relay.RunOnce(relayTestRuntimeWithLogger(logger))
    if nil != runErr || 0 != published {
        t.Fatalf("expected nothing published and no error, got %d, %v", published, runErr)
    }

    if 3 != len(repository.calls) || "reschedule" != repository.calls[0].kind || 8 != repository.calls[0].id || 1 != repository.calls[0].attempts || "reschedule" != repository.calls[1].kind || 7 != repository.calls[1].id || 1 != repository.calls[1].attempts {
        t.Fatalf("expected the refused probe and the failed row each charged one attempt, got %+v", repository.calls)
    }

    if "reschedule" != repository.calls[2].kind || 9 != repository.calls[2].id || 0 != repository.calls[2].attempts || false == strings.HasPrefix(repository.calls[2].lastError, "held behind outbox row 7") {
        t.Fatalf("expected the row after the probe held behind the failed row, got %+v", repository.calls[2])
    }

    for _, record := range logger.errorRecords() {
        if true == record.logContext["transportUnavailable"] {
            t.Fatalf("expected no outage record for a transport that answered, got %+v", record)
        }
    }
}

func TestRelay_AProbeRefusedOnAVerdictWhoseOwnWriteFailedStillChargesTheFirstRow(t *testing.T) {
    repository := &fakeRepository{
        due: []Pending{
            {Id: 7, TypeName: "string", Payload: []byte("oversize"), Attempts: 0},
            {Id: 8, TypeName: "string", Payload: []byte("refused"), Attempts: 0},
            {Id: 9, TypeName: "string", Payload: []byte("z"), Attempts: 0},
        },
        rescheduleErrFor: map[int64]error{8: errors.New("database unreachable")},
    }
    transport := &fakeTransport{unavailableFor: map[any]bool{"oversize": true}, failFor: map[any]bool{"refused": true}}
    logger := &recordingLogger{}

    relay := NewRelay(repository, transport, &stringCodec{}, RelayConfig{MaxAttempts: bound.Of(4)})

    if _, runErr := relay.RunOnce(relayTestRuntimeWithLogger(logger)); nil == runErr {
        t.Fatal("expected the probe's failed write reported")
    }

    for _, call := range repository.calls {
        if "uncharged" == call.kind && int64(7) == call.id {
            t.Fatalf("expected the first row charged, the transport having answered the probe, got it handed back uncharged: %+v", repository.calls)
        }
    }

    if 2 > len(repository.calls) || "reschedule" != repository.calls[1].kind || 7 != repository.calls[1].id || 1 != repository.calls[1].attempts {
        t.Fatalf("expected the first row charged one attempt, got %+v", repository.calls)
    }

    if 0 != relay.outagePasses.Load() {
        t.Fatalf("expected no outage pass counted, got %d", relay.outagePasses.Load())
    }

    for _, record := range logger.errorRecords() {
        if true == record.logContext["transportUnavailable"] {
            t.Fatalf("expected no outage record for a transport that answered, got %+v", record)
        }
    }
}

func TestRelay_AProbeWhoseResolutionWriteFailedHandsTheFirstRowBackAsAnOutage(t *testing.T) {
    repository := &fakeRepository{
        due: []Pending{
            {Id: 1, TypeName: "string", Payload: []byte("down"), Attempts: 2},
            {Id: 2, TypeName: "string", Payload: []byte("b"), Headers: "{", Attempts: 0},
        },
        markDeadErr: errors.New("database unreachable"),
    }

    relay := NewRelay(repository, &fakeTransport{unavailableFor: map[any]bool{"down": true}}, &stringCodec{}, RelayConfig{})

    if _, runErr := relay.RunOnce(relayTestRuntime()); nil == runErr {
        t.Fatal("expected the probe's failed write reported")
    }

    handedBack := false
    for _, call := range repository.calls {
        if "uncharged" == call.kind && int64(1) == call.id {
            handedBack = true
        }

        if "reschedule" == call.kind && int64(1) == call.id {
            t.Fatalf("expected the first row uncharged, got %+v", repository.calls)
        }
    }

    if false == handedBack || 1 != relay.outagePasses.Load() {
        t.Fatalf("expected the first row handed back uncharged and one outage pass counted, got %+v, %d", repository.calls, relay.outagePasses.Load())
    }
}

type contextCheckingRecordRepository struct {
    cancellingRepository
}

func (instance *contextCheckingRecordRepository) RecordDeliveryAttempt(runtimeInstance containercontract.Runtime, id int64, claimToken string, options RecordDeliveryAttemptOptions) (RecordDeliveryAttemptResult, error) {
    if contextErr := runtimeInstance.Context().Err(); nil != contextErr {
        return RecordDeliveryAttemptResult{}, contextErr
    }

    return instance.fakeRepository.RecordDeliveryAttempt(runtimeInstance, id, claimToken, options)
}

func TestRelay_ARunCancelledAfterItsClaimStillRecordsTheFirstRowsDeliveryAttempt(t *testing.T) {
    runContext, cancel := context.WithCancel(context.Background())
    defer cancel()

    repository := &contextCheckingRecordRepository{cancellingRepository: cancellingRepository{
        fakeRepository: fakeRepository{due: []Pending{{Id: 1, TypeName: "string", Payload: []byte("a")}}},
        cancel:         cancel,
    }}

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    published, runErr := NewRelay(repository, &fakeTransport{}, &stringCodec{}, RelayConfig{}).RunOnce(runtime.NewRun(runContext, serviceContainer.NewScope()))
    if nil != runErr || 1 != published {
        t.Fatalf("expected the first row's attempt recorded on a context the run's cancellation does not reach, got %d, %v", published, runErr)
    }

    if 1 != len(repository.calls) || "sent" != repository.calls[0].kind || 1 != repository.calls[0].id {
        t.Fatalf("expected the row settled, got %+v", repository.calls)
    }
}

func TestRelay_AnOutageNeverReachesTheAttemptCapsAndItsBackoffGrowsToItsMaximum(t *testing.T) {
    repository := &fakeRepository{due: []Pending{{Id: 7, TypeName: "string", Payload: []byte("x"), Attempts: 0}}}
    transport := &fakeTransport{unavailable: true}
    logger := &recordingLogger{}

    relay := NewRelay(repository, transport, &stringCodec{}, RelayConfig{MaxAttempts: bound.Of(1), UnavailableBackoff: bound.Backoff{Initial: bound.Of(time.Second), Max: bound.Of(5 * time.Second)}})

    for pass := 0; pass < 10; pass++ {
        before := time.Now()
        relay.RunOnce(relayTestRuntimeWithLogger(logger))

        last := repository.calls[len(repository.calls)-1]
        if "uncharged" != last.kind {
            t.Fatalf("pass %d: expected the row handed back uncharged, got %+v", pass, last)
        }

        expected := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 5 * time.Second}[min(pass, 3)]
        if waited := last.availableAt.Sub(before); expected-time.Second/2 > waited || expected+time.Second/2 < waited {
            t.Fatalf("pass %d: expected a backoff of %v, got %v", pass, expected, waited)
        }
    }

    if 1 != len(logger.errorRecords()) {
        t.Fatalf("expected one ERROR record for the whole outage, got %d", len(logger.errorRecords()))
    }

    transport.unavailable = false
    if published, _ := relay.RunOnce(relayTestRuntimeWithLogger(logger)); 1 != published {
        t.Fatalf("expected the row delivered once the transport answers, got %d", published)
    }

    if 0 != relay.outagePasses.Load() {
        t.Fatalf("expected a delivered row to end the outage, got %d passes", relay.outagePasses.Load())
    }

    recovered := false
    for _, record := range logger.records {
        if loggingcontract.LevelInfo == record.level && "outbox relay transport answers again" == record.message {
            recovered = true
        }
    }

    if false == recovered {
        t.Fatal("expected one INFO record when the transport answers again")
    }
}

func TestRelay_ABrokerVerdictEndsARunningOutage(t *testing.T) {
    repository := &fakeRepository{due: []Pending{{Id: 7, TypeName: "string", Payload: []byte("x"), Attempts: 0}}}
    transport := &fakeTransport{unavailable: true}

    relay := NewRelay(repository, transport, &stringCodec{}, RelayConfig{MaxAttempts: bound.Of(9)})

    relay.RunOnce(relayTestRuntime())
    relay.RunOnce(relayTestRuntime())

    transport.unavailable = false
    transport.fail = true
    relay.RunOnce(relayTestRuntime())

    if 0 != relay.outagePasses.Load() {
        t.Fatalf("expected a failure the broker answered to end the outage, got %d passes", relay.outagePasses.Load())
    }
}

func TestRelay_AMarkedPanicIsChargedAsADeliveryFailure(t *testing.T) {
    repository := &fakeRepository{due: []Pending{{Id: 7, TypeName: "string", Payload: []byte("x"), Attempts: 0}}}
    transport := &fakeTransport{panicMarked: true}

    relay := NewRelay(repository, transport, &stringCodec{}, RelayConfig{})

    relay.RunOnce(relayTestRuntime())

    if 1 != len(repository.calls) || "reschedule" != repository.calls[0].kind || 1 != repository.calls[0].attempts {
        t.Fatalf("expected a panicking send charged an attempt even when its value is marked, got %+v", repository.calls)
    }
}

func TestRelay_AnOutageWhoseFirstHandBackWriteFailedIsRecordedByTheNextPass(t *testing.T) {
    repository := &fakeRepository{due: []Pending{{Id: 7, TypeName: "string", Payload: []byte("x"), Attempts: 0}}, rescheduleErr: errors.New("database hiccup")}
    transport := &fakeTransport{unavailable: true}
    logger := &recordingLogger{}

    relay := NewRelay(repository, transport, &stringCodec{}, RelayConfig{})

    relay.RunOnce(relayTestRuntimeWithLogger(logger))

    if 0 != len(logger.errorRecords()) {
        t.Fatalf("expected no outage record while the hand-back write fails, got %+v", logger.errorRecords())
    }

    repository.rescheduleErr = nil
    relay.RunOnce(relayTestRuntimeWithLogger(logger))
    relay.RunOnce(relayTestRuntimeWithLogger(logger))

    if records := logger.errorRecords(); 1 != len(records) || true != records[0].logContext["transportUnavailable"] {
        t.Fatalf("expected one outage record once a hand-back is written, got %+v", records)
    }
}

func TestRelay_AnOutageAfterARecoveryWritesARecordOfItsOwn(t *testing.T) {
    repository := &fakeRepository{due: []Pending{{Id: 7, TypeName: "string", Payload: []byte("x"), Attempts: 0}}}
    transport := &fakeTransport{unavailable: true}
    logger := &recordingLogger{}

    relay := NewRelay(repository, transport, &stringCodec{}, RelayConfig{})

    relay.RunOnce(relayTestRuntimeWithLogger(logger))
    relay.RunOnce(relayTestRuntimeWithLogger(logger))

    transport.unavailable = false
    relay.RunOnce(relayTestRuntimeWithLogger(logger))

    transport.unavailable = true
    relay.RunOnce(relayTestRuntimeWithLogger(logger))

    if records := logger.errorRecords(); 2 != len(records) {
        t.Fatalf("expected one outage record per outage, got %d", len(records))
    }
}

type noLockLocker struct{}

func (instance *noLockLocker) CreateLock(_ string, options lockcontract.CreateLockOptions) (lockcontract.Lock, error) {
    return nil, nil
}

func TestRelay_ALockerAnsweringNoLockIsTheRunsError(t *testing.T) {
    repository := &fakeRepository{due: []Pending{{Id: 1, TypeName: "string", Payload: []byte("x")}}}
    transport := &fakeTransport{}

    relay := NewRelay(repository, transport, &stringCodec{}, RelayConfig{Locker: &noLockLocker{}})

    published, runErr := relay.RunOnce(relayTestRuntime())
    if nil == runErr || false == strings.Contains(runErr.Error(), "the locker answered no lock") || 0 != published || 0 != len(transport.sent) {
        t.Fatalf("expected the no-lock refusal as the run's error and no work, got %d %v", published, runErr)
    }
}

func TestRelay_ABatchEndedByAFailureReleasesItsClaimOnceWithTheBatchsToken(t *testing.T) {
    repository := &rescheduleRefusingRepository{
        fakeRepository: fakeRepository{due: []Pending{
            {Id: 1, TypeName: "string", Payload: []byte("a"), ClaimToken: "batch-token"},
            {Id: 2, TypeName: "string", Payload: []byte("b"), ClaimToken: "batch-token"},
            {Id: 3, TypeName: "string", Payload: []byte("c"), ClaimToken: "batch-token"},
        }},
        refusedId: 2,
    }

    relay := NewRelay(repository, &fakeTransport{fail: true}, &stringCodec{}, RelayConfig{})

    if _, runErr := relay.RunOnce(relayTestRuntime()); nil == runErr {
        t.Fatal("expected the failed hold write reported")
    }

    if 1 != len(repository.releasedTokens) || "batch-token" != repository.releasedTokens[0] {
        t.Fatalf("expected one release under the batch's token, got %v", repository.releasedTokens)
    }

    if false == reflect.DeepEqual([]int64{3}, repository.releases[0].ids) {
        t.Fatalf("expected only the row after the refused hold released, the refused row keeping its claim, got %v", repository.releases[0].ids)
    }
}

func TestRelay_AFailedMarkSentMidBatchReleasesOnlyTheRowsAfterIt(t *testing.T) {
    repository := &markSentFailingRepository{fakeRepository{due: []Pending{
        {Id: 1, TypeName: "string", Payload: []byte("a"), ClaimToken: "batch-token"},
        {Id: 2, TypeName: "string", Payload: []byte("b"), ClaimToken: "batch-token"},
        {Id: 3, TypeName: "string", Payload: []byte("c"), ClaimToken: "batch-token"},
    }}}

    if _, runErr := NewRelay(repository, &fakeTransport{}, &stringCodec{}, RelayConfig{}).RunOnce(relayTestRuntime()); nil == runErr {
        t.Fatal("expected the failing MarkSent to surface")
    }

    if 1 != len(repository.releases) || false == reflect.DeepEqual([]int64{2, 3}, repository.releases[0].ids) || "batch-token" != repository.releasedTokens[0] {
        t.Fatalf("expected one release of rows 2 and 3 under the batch's token, got %+v", repository.releases)
    }
}

func TestRelay_AFailedDeliveryAttemptRecordMidBatchReleasesOnlyTheRowsAfterIt(t *testing.T) {
    repository := &recordRefusingRepository{
        fakeRepository: fakeRepository{due: []Pending{
            {Id: 1, TypeName: "string", Payload: []byte("a"), ClaimToken: "batch-token"},
            {Id: 2, TypeName: "string", Payload: []byte("b"), ClaimToken: "batch-token"},
            {Id: 3, TypeName: "string", Payload: []byte("c"), ClaimToken: "batch-token"},
        }},
        refusedId: 2,
    }

    if _, runErr := NewRelay(repository, &fakeTransport{}, &stringCodec{}, RelayConfig{}).RunOnce(relayTestRuntime()); nil == runErr {
        t.Fatal("expected the failing delivery attempt record to surface")
    }

    if 1 != len(repository.releases) || false == reflect.DeepEqual([]int64{3}, repository.releases[0].ids) {
        t.Fatalf("expected one release of row 3, got %+v", repository.releases)
    }
}

func TestRelay_AFailedOutageResolutionReleasesOnlyTheRowsAfterTheProbe(t *testing.T) {
    repository := &fakeRepository{
        due: []Pending{
            {Id: 1, TypeName: "string", Payload: []byte("a"), ClaimToken: "batch-token"},
            {Id: 2, TypeName: "string", Payload: []byte("b"), ClaimToken: "batch-token"},
            {Id: 3, TypeName: "string", Payload: []byte("c"), ClaimToken: "batch-token"},
        },
        rescheduleErr: errors.New("database unreachable"),
    }

    if _, runErr := NewRelay(repository, &fakeTransport{unavailable: true}, &stringCodec{}, RelayConfig{}).RunOnce(relayTestRuntime()); nil == runErr {
        t.Fatal("expected the failed outage resolution reported")
    }

    if 1 != len(repository.releases) || false == reflect.DeepEqual([]int64{3}, repository.releases[0].ids) {
        t.Fatalf("expected one release of row 3, got %+v", repository.releases)
    }

    /* the probe is written for even though the first row's write failed, so no row is left in flight */
    probeHandedBack := false
    for _, call := range repository.calls {
        if "uncharged" == call.kind && int64(2) == call.id {
            probeHandedBack = true
        }
    }

    if false == probeHandedBack {
        t.Fatalf("expected the probe row handed back uncharged, got %+v", repository.calls)
    }
}

func TestRelay_AnOutageResolutionWhoseClaimWasLostIsNoFailureAndTheBatchContinues(t *testing.T) {
    repository := &fakeRepository{
        due: []Pending{
            {Id: 1, TypeName: "string", Payload: []byte("a"), ClaimToken: "batch-token"},
            {Id: 2, TypeName: "string", Payload: []byte("b"), ClaimToken: "batch-token"},
            {Id: 3, TypeName: "string", Payload: []byte("c"), ClaimToken: "batch-token"},
        },
        rescheduleErr: exception.NewError(ErrClaimLost.Error(), nil, ErrClaimLost),
    }

    published, runErr := NewRelay(repository, &fakeTransport{unavailableFor: map[any]bool{"a": true}}, &stringCodec{}, RelayConfig{}).RunOnce(relayTestRuntime())
    if nil != runErr || 2 != published {
        t.Fatalf("expected the lost claim no failure and the probe and the next row published, got %d published, %v", published, runErr)
    }
}

func TestRelay_AClaimLostOutageResolutionBehindAProbeRefusedOnAVerdictHoldsTheRowsAfterTheProbe(t *testing.T) {
    repository := &fakeRepository{
        due: []Pending{
            {Id: 1, TypeName: "string", Payload: []byte("a"), ClaimToken: "batch-token"},
            {Id: 2, TypeName: "string", Payload: []byte("b"), ClaimToken: "batch-token"},
            {Id: 3, TypeName: "string", Payload: []byte("c"), ClaimToken: "batch-token"},
        },
        rescheduleErrFor: map[int64]error{1: exception.NewError(ErrClaimLost.Error(), nil, ErrClaimLost)},
    }
    transport := &fakeTransport{unavailableFor: map[any]bool{"a": true}, failFor: map[any]bool{"b": true}}

    published, runErr := NewRelay(repository, transport, &stringCodec{}, RelayConfig{}).RunOnce(relayTestRuntime())
    if nil != runErr || 0 != published {
        t.Fatalf("expected nothing published and no failure, got %d published, %v", published, runErr)
    }

    if 0 != len(transport.sent) {
        t.Fatalf("expected the row after the refused probe held, not sent, got %v", transport.sent)
    }
}

func TestRelay_ARunCancelledDuringTheHoldReleasesUnderADetachedBoundedRuntime(t *testing.T) {
    type contextKey string

    runContext, cancel := context.WithCancel(context.WithValue(context.Background(), contextKey("trace"), "kept"))
    defer cancel()
    runtimeInstance := runtime.NewRun(runContext, container.NewContainer(container.ContainerConfig{}).NewScope())

    repository := &cancellingRescheduleRepository{
        fakeRepository: fakeRepository{due: []Pending{
            {Id: 1, TypeName: "string", Payload: []byte("a"), ClaimToken: "batch-token"},
            {Id: 2, TypeName: "string", Payload: []byte("b"), ClaimToken: "batch-token"},
            {Id: 3, TypeName: "string", Payload: []byte("c"), ClaimToken: "batch-token"},
            {Id: 4, TypeName: "string", Payload: []byte("d"), ClaimToken: "batch-token"},
        }},
        cancelAtId: 2,
        cancel:     cancel,
    }

    resolutionTimeout := 3 * time.Second
    startedAt := time.Now()

    _, runErr := NewRelay(repository, &fakeTransport{fail: true}, &stringCodec{}, RelayConfig{ResolutionTimeout: bound.Of(resolutionTimeout)}).RunOnce(runtimeInstance)
    if nil == runErr || false == strings.Contains(runErr.Error(), "hold interrupted by the run's cancellation") {
        t.Fatalf("expected the hold interrupted by the cancellation, got %v", runErr)
    }

    if 1 != len(repository.releases) {
        t.Fatalf("expected one release, got %+v", repository.releases)
    }

    release := repository.releases[0]
    if false == reflect.DeepEqual([]int64{3, 4}, release.ids) {
        t.Fatalf("expected the rows not yet held released, got %v", release.ids)
    }

    if nil != release.contextErr {
        t.Fatalf("expected the release context live under a cancelled run, got %v", release.contextErr)
    }

    if false == release.hasDeadline || release.deadline.After(time.Now().Add(resolutionTimeout)) || release.deadline.Before(startedAt) {
        t.Fatalf("expected a release deadline within ResolutionTimeout, got %v (set %v)", release.deadline, release.hasDeadline)
    }

    if "kept" != release.runtimeInstance.Context().Value(contextKey("trace")) || runtimeInstance.Scope() != release.runtimeInstance.Scope() {
        t.Fatal("expected the release runtime to keep the run's values and scope")
    }
}

func TestRelay_ABatchThatResolvesEveryRowReleasesNothing(t *testing.T) {
    drained := &fakeRepository{due: []Pending{
        {Id: 1, TypeName: "string", Payload: []byte("a"), ClaimToken: "batch-token"},
        {Id: 2, TypeName: "string", Payload: []byte("b"), ClaimToken: "batch-token"},
    }}

    if _, runErr := NewRelay(drained, &fakeTransport{}, &stringCodec{}, RelayConfig{}).RunOnce(relayTestRuntime()); nil != runErr {
        t.Fatalf("unexpected run error: %v", runErr)
    }

    held := &fakeRepository{due: []Pending{
        {Id: 1, TypeName: "string", Payload: []byte("a"), ClaimToken: "batch-token"},
        {Id: 2, TypeName: "string", Payload: []byte("b"), ClaimToken: "batch-token"},
    }}

    if _, runErr := NewRelay(held, &fakeTransport{fail: true}, &stringCodec{}, RelayConfig{}).RunOnce(relayTestRuntime()); nil != runErr {
        t.Fatalf("unexpected run error: %v", runErr)
    }

    lastRow := &markSentFailingRepository{fakeRepository{due: []Pending{
        {Id: 1, TypeName: "string", Payload: []byte("a"), ClaimToken: "batch-token"},
    }}}

    if _, runErr := NewRelay(lastRow, &fakeTransport{}, &stringCodec{}, RelayConfig{}).RunOnce(relayTestRuntime()); nil == runErr {
        t.Fatal("expected the failing MarkSent to surface")
    }

    if 0 != len(drained.releasedTokens) || 0 != len(held.releasedTokens) || 0 != len(lastRow.releasedTokens) {
        t.Fatalf("expected no release once every row is resolved or handed back, or when the failure is at the last row, got %v, %v and %v", drained.releasedTokens, held.releasedTokens, lastRow.releasedTokens)
    }
}

func TestRelay_AFailedReleaseIsLoggedAndTheBatchsOwnErrorIsAnswered(t *testing.T) {
    repository := &rescheduleRefusingRepository{
        fakeRepository: fakeRepository{
            due: []Pending{
                {Id: 1, TypeName: "string", Payload: []byte("a"), ClaimToken: "batch-token"},
                {Id: 2, TypeName: "string", Payload: []byte("b"), ClaimToken: "batch-token"},
                {Id: 3, TypeName: "string", Payload: []byte("c"), ClaimToken: "batch-token"},
            },
            releaseErr: errors.New("release refused"),
        },
        refusedId: 2,
    }
    logger := &recordingLogger{}

    relay := NewRelay(repository, &fakeTransport{fail: true}, &stringCodec{}, RelayConfig{})

    _, runErr := relay.RunOnce(relayTestRuntimeWithLogger(logger))
    if nil == runErr || false == strings.Contains(runErr.Error(), "hold write failed") || true == strings.Contains(fmt.Sprint(exception.BuildCauseChain(runErr, 8)), "release refused") {
        t.Fatalf("expected the hold failure answered without the release failure, got %v", runErr)
    }

    released := 0
    for _, message := range logger.errorMessages() {
        if true == strings.Contains(message, "claim release failed") {
            released++
        }
    }

    if 1 != released {
        t.Fatalf("expected one claim release failure record, got %v", logger.errorMessages())
    }
}

func TestRelay_TheDefaultLockNameCarriesTheNamespace(t *testing.T) {
    for label, testCase := range map[string]struct {
        lockName        string
        transportName   string
        runtimeInstance containercontract.Runtime
        expected        string
    }{
        "the runtime's namespace":             {lockName: "", runtimeInstance: runtimeWithNamespace(t, "shop"), expected: "shop:outbox:relay"},
        "a runtime with no configuration":     {lockName: "", runtimeInstance: relayTestRuntime(), expected: "melody:outbox:relay"},
        "an explicit name under a namespace":  {lockName: "legacy:relay", runtimeInstance: runtimeWithNamespace(t, "shop"), expected: "legacy:relay"},
        "a named relay":                       {transportName: "orders", runtimeInstance: runtimeWithNamespace(t, "shop"), expected: "shop:outbox:relay:orders"},
        "a named relay with no configuration": {transportName: "billing", runtimeInstance: relayTestRuntime(), expected: "melody:outbox:relay:billing"},
        "an explicit name for a named relay":  {lockName: "legacy:relay", transportName: "orders", runtimeInstance: relayTestRuntime(), expected: "legacy:relay"},
    } {
        locker := &fakeLocker{acquire: false}
        relay := NewRelay(&fakeRepository{}, &fakeTransport{}, &stringCodec{}, RelayConfig{Locker: locker, LockName: testCase.lockName, TransportName: testCase.transportName})

        if _, runErr := relay.RunOnce(testCase.runtimeInstance); nil != runErr {
            t.Fatalf("%s: unexpected run error: %v", label, runErr)
        }

        if 1 != len(locker.names) || testCase.expected != locker.names[0] {
            t.Fatalf("%s: expected the lock %q, got %v", label, testCase.expected, locker.names)
        }
    }
}

func TestRelay_PublishesTheRowsHeadersAsAStamp(t *testing.T) {
    repository := &fakeRepository{due: []Pending{{Id: 42, TypeName: "string", Payload: []byte("hello"), Headers: `{"request-id":"request-7","tenant":"north"}`}}}
    transport := &fakeTransport{}

    if _, runErr := NewRelay(repository, transport, &stringCodec{}, RelayConfig{}).RunOnce(relayTestRuntime()); nil != runErr {
        t.Fatalf("run once: %v", runErr)
    }

    if 1 != len(transport.envelopes) {
        t.Fatalf("expected one published envelope, got %d", len(transport.envelopes))
    }

    headers := messagebus.Headers(transport.envelopes[0])
    if 2 != len(headers) || "request-7" != headers["request-id"] || "north" != headers["tenant"] {
        t.Fatalf("expected the row's headers on the envelope, got %v", headers)
    }

    if messageId, present := messagebus.MessageId(transport.envelopes[0]); false == present || "melody-outbox-42" != messageId {
        t.Fatalf("expected the message id beside the headers, got %q", messageId)
    }

    if 1 != len(repository.calls) || "sent" != repository.calls[0].kind {
        t.Fatalf("expected the row marked sent, got %+v", repository.calls)
    }
}

func TestRelay_ARowWithoutHeadersPublishesNoHeadersStamp(t *testing.T) {
    repository := &fakeRepository{due: []Pending{{Id: 42, TypeName: "string", Payload: []byte("hello")}}}
    transport := &fakeTransport{}

    if _, runErr := NewRelay(repository, transport, &stringCodec{}, RelayConfig{}).RunOnce(relayTestRuntime()); nil != runErr {
        t.Fatalf("run once: %v", runErr)
    }

    if _, found := messagebus.LastStampOfType[messagebus.HeadersStamp](transport.envelopes[0]); true == found {
        t.Fatalf("expected no headers stamp for a row with no headers")
    }
}

func TestRelay_UndecodableHeadersAreDeadLettered(t *testing.T) {
    repository := &fakeRepository{due: []Pending{{Id: 9, TypeName: "string", Payload: []byte("hello"), Headers: `{"request-id":`}}}
    transport := &fakeTransport{}

    if _, runErr := NewRelay(repository, transport, &stringCodec{}, RelayConfig{}).RunOnce(relayTestRuntime()); nil != runErr {
        t.Fatalf("run once: %v", runErr)
    }

    if 0 != len(transport.envelopes) {
        t.Fatalf("expected nothing published, got %d", len(transport.envelopes))
    }

    if 1 != len(repository.calls) || "dead" != repository.calls[0].kind || false == strings.HasPrefix(repository.calls[0].lastError, "headers: ") {
        t.Fatalf("expected the row dead-lettered with a headers: error, got %+v", repository.calls)
    }
}

func TestRelay_ClaimsTheRowsOfItsTransportName(t *testing.T) {
    for _, transportName := range []string{"", "orders"} {
        repository := &fakeRepository{}

        if _, runErr := NewRelay(repository, &fakeTransport{}, &stringCodec{}, RelayConfig{TransportName: transportName}).RunOnce(relayTestRuntime()); nil != runErr {
            t.Fatalf("run once: %v", runErr)
        }

        if 1 != len(repository.claimOptions) || transportName != repository.claimOptions[0].Transport {
            t.Fatalf("expected the claim narrowed to %q, got %+v", transportName, repository.claimOptions)
        }
    }
}

func TestRelay_TwoNamedRelaysOverOneLockerDoNotExcludeEachOther(t *testing.T) {
    locker := lock.NewInMemoryLocker(lock.InMemoryLockerConfig{})
    runtimeInstance := relayTestRuntime()

    ordersLock, createErr := locker.CreateLock("melody:outbox:relay:orders", lockcontract.CreateLockOptions{Ttl: bound.Of(time.Minute)})
    if nil != createErr {
        t.Fatalf("create the orders lock: %v", createErr)
    }

    if acquired, acquireErr := ordersLock.Acquire(runtimeInstance); nil != acquireErr || false == acquired {
        t.Fatalf("expected the orders relay's lock held, got %v %v", acquired, acquireErr)
    }
    defer ordersLock.Release(runtimeInstance)

    ordersTransport := &fakeTransport{}
    ordersRelay := NewRelay(&fakeRepository{due: []Pending{{Id: 1, TypeName: "string", Payload: []byte("order"), Transport: "orders"}}}, ordersTransport, &stringCodec{}, RelayConfig{Locker: locker, TransportName: "orders"})
    if published, runErr := ordersRelay.RunOnce(runtimeInstance); nil != runErr || 0 != published || 0 != len(ordersTransport.envelopes) {
        t.Fatalf("expected the orders relay to wait on its own held lock, got %d %v", published, runErr)
    }

    billingTransport := &fakeTransport{}
    billingRelay := NewRelay(&fakeRepository{due: []Pending{{Id: 2, TypeName: "string", Payload: []byte("invoice"), Transport: "billing"}}}, billingTransport, &stringCodec{}, RelayConfig{Locker: locker, TransportName: "billing"})
    published, runErr := billingRelay.RunOnce(runtimeInstance)
    if nil != runErr {
        t.Fatalf("billing run once: %v", runErr)
    }

    if 1 != published || 1 != len(billingTransport.envelopes) {
        t.Fatalf("expected the billing relay to drain while the orders relay holds its lock, got %d published", published)
    }
}

func TestRelay_TheMessageIdCarriesANonDefaultTable(t *testing.T) {
    for label, testCase := range map[string]struct {
        table    string
        expected string
    }{
        "a row with no table": {table: "", expected: "melody-outbox-1"},
        "the default table":   {table: DefaultTableName, expected: "melody-outbox-1"},
        "another table":       {table: "orders_outbox", expected: "melody-outbox-orders_outbox-1"},
    } {
        transport := &fakeTransport{}
        repository := &fakeRepository{due: []Pending{{Id: 1, TypeName: "string", Payload: []byte("first"), Table: testCase.table}}}

        if _, runErr := NewRelay(repository, transport, &stringCodec{}, RelayConfig{}).RunOnce(relayTestRuntime()); nil != runErr {
            t.Fatalf("%s: run once: %v", label, runErr)
        }

        if messageId, present := messagebus.MessageId(transport.envelopes[0]); false == present || testCase.expected != messageId {
            t.Fatalf("%s: expected the message id %q, got %q", label, testCase.expected, messageId)
        }
    }
}

func TestRelay_TwoTablesOverOneTransportPublishDistinctMessageIds(t *testing.T) {
    transport := &fakeTransport{}
    for _, row := range []Pending{
        {Id: 1, TypeName: "string", Payload: []byte("orders:first"), Table: "orders_outbox"},
        {Id: 1, TypeName: "string", Payload: []byte("billing:first"), Table: "billing_outbox"},
    } {
        repository := &fakeRepository{due: []Pending{row}}
        if _, runErr := NewRelay(repository, transport, &stringCodec{}, RelayConfig{}).RunOnce(relayTestRuntime()); nil != runErr {
            t.Fatalf("run once: %v", runErr)
        }
    }

    if 2 != len(transport.envelopes) {
        t.Fatalf("expected two deliveries, got %d", len(transport.envelopes))
    }

    first, _ := messagebus.MessageId(transport.envelopes[0])
    second, _ := messagebus.MessageId(transport.envelopes[1])
    if first == second {
        t.Fatalf("expected the rows of two tables to publish distinct message ids, both %q", first)
    }
}

func TestRelay_AFailedLeaseReleaseWhoseLoggerPanicsDoesNotTakeTheRunDown(t *testing.T) {
    lock := &fakeLock{acquire: true, releaseErr: errors.New("release script failed")}

    relay := NewRelay(&fakeRepository{due: []Pending{{Id: 1, TypeName: "string", Payload: []byte("a")}}}, &fakeTransport{}, &stringCodec{}, RelayConfig{
        Locker: &fakeLocker{lock: lock},
    })

    if _, runErr := runOnceContained(t, relay, relayTestRuntimeWithLogger(&panickingErrorLogger{})); nil != runErr {
        t.Fatalf("run once: %v", runErr)
    }
}

func TestRelay_WithLockerFailureOpenALockerThatErrsStillDrainsTheBatch(t *testing.T) {
    lockers := map[string]*fakeLocker{
        "create":  {createErr: exception.MarkInfrastructureFailure(errors.New("the locker is unreachable"))},
        "acquire": {lock: &fakeLock{acquireErr: exception.MarkInfrastructureFailure(errors.New("the locker is unreachable"))}},
    }

    for name, locker := range lockers {
        repository := &fakeRepository{due: []Pending{{Id: 1, TypeName: "string", Payload: []byte("a")}, {Id: 2, TypeName: "string", Payload: []byte("b")}}}
        transport := &fakeTransport{}

        relay := NewRelay(repository, transport, &stringCodec{}, RelayConfig{Locker: locker, LockerFailureOpen: true})

        published, runErr := relay.RunOnce(relayTestRuntime())
        if nil != runErr || 2 != published || 2 != len(transport.sent) {
            t.Fatalf("%s: expected the batch drained without the lease, got %d %v", name, published, runErr)
        }
    }
}

func TestRelay_WithLockerFailureOpenALeaseHeldElsewhereStillAnswersZero(t *testing.T) {
    repository := &fakeRepository{due: []Pending{{Id: 1, TypeName: "string", Payload: []byte("x")}}}
    transport := &fakeTransport{}

    relay := NewRelay(repository, transport, &stringCodec{}, RelayConfig{Locker: &fakeLocker{acquire: false}, LockerFailureOpen: true})

    published, runErr := relay.RunOnce(relayTestRuntime())
    if nil != runErr || 0 != published || 0 != len(transport.sent) || 0 != len(repository.claimLimits) {
        t.Fatalf("expected a lease held elsewhere to answer 0 and claim nothing, got %d %v", published, runErr)
    }
}

func TestRelay_WithLockerFailureOpenTheRunsOwnCancellationIsNoOutage(t *testing.T) {
    repository := &fakeRepository{due: []Pending{{Id: 1, TypeName: "string", Payload: []byte("x")}}}
    transport := &fakeTransport{}
    logger := &recordingLogger{}

    relay := NewRelay(repository, transport, &stringCodec{}, RelayConfig{Locker: &fakeLocker{lock: &fakeLock{acquireErr: exception.MarkInfrastructureFailure(context.Canceled)}}, LockerFailureOpen: true})

    cancelled, cancel := context.WithCancel(context.Background())
    cancel()

    published, runErr := relay.RunOnce(runtime.WithContext(relayTestRuntimeWithLogger(logger), cancelled))
    if nil == runErr || 0 != published || 0 != len(transport.sent) || 0 != len(repository.claimLimits) || 0 != len(logger.records) || true == relay.lockerOutage.Load() {
        t.Fatalf("expected a cancelled run ended with nothing claimed and nothing journalled, got %d %v %+v", published, runErr, logger.records)
    }
}

func TestRelay_WithLockerFailureOpenALockerRefusalIsNoOutage(t *testing.T) {
    refusal := errors.New("the locker refuses the lock name")
    repository := &fakeRepository{due: []Pending{{Id: 1, TypeName: "string", Payload: []byte("x")}}}
    transport := &fakeTransport{}

    for name, locker := range map[string]*fakeLocker{"create": {createErr: refusal}, "acquire": {lock: &fakeLock{acquireErr: refusal}}} {
        relay := NewRelay(repository, transport, &stringCodec{}, RelayConfig{Locker: locker, LockerFailureOpen: true})

        if published, runErr := relay.RunOnce(relayTestRuntime()); false == errors.Is(runErr, refusal) || 0 != published || 0 != len(transport.sent) || 0 != len(repository.claimLimits) {
            t.Fatalf("%s: expected an unmarked refusal to end the run, got %d %v", name, published, runErr)
        }
    }
}

func TestRelay_WithLockerFailureOpenTheOutageIsJournalledOncePerOutageAndTheRecoveryOnce(t *testing.T) {
    lock := &fakeLock{acquire: true, acquireErr: exception.MarkInfrastructureFailure(errors.New("the locker is unreachable"))}
    repository := &fakeRepository{}
    logger := &recordingLogger{}

    relay := NewRelay(repository, &fakeTransport{}, &stringCodec{}, RelayConfig{Locker: &fakeLocker{lock: lock}, LockerFailureOpen: true})

    countLevel := func(level loggingcontract.Level, message string) int {
        logger.mutex.Lock()
        defer logger.mutex.Unlock()

        count := 0
        for _, record := range logger.records {
            if level == record.level && message == record.message {
                count++
            }
        }

        return count
    }

    for range 3 {
        relay.RunOnce(relayTestRuntimeWithLogger(logger))
    }

    if 1 != countLevel(loggingcontract.LevelWarning, "outbox relay locker failed, draining without the lease") {
        t.Fatalf("expected one warning for the outage, got %+v", logger.records)
    }

    lock.acquireErr = nil
    for range 3 {
        relay.RunOnce(relayTestRuntimeWithLogger(logger))
    }

    if 1 != countLevel(loggingcontract.LevelInfo, "outbox relay locker answers again") {
        t.Fatalf("expected one info for the recovery, got %+v", logger.records)
    }

    lock.acquireErr = exception.MarkInfrastructureFailure(errors.New("the locker is unreachable again"))
    relay.RunOnce(relayTestRuntimeWithLogger(logger))

    if 2 != countLevel(loggingcontract.LevelWarning, "outbox relay locker failed, draining without the lease") {
        t.Fatalf("expected a second outage journalled once more, got %+v", logger.records)
    }
}

func TestRelay_TheZeroValueStillEndsTheRunOnALockerError(t *testing.T) {
    refusal := exception.MarkInfrastructureFailure(errors.New("the locker is unreachable"))
    repository := &fakeRepository{due: []Pending{{Id: 1, TypeName: "string", Payload: []byte("x")}}}
    transport := &fakeTransport{}

    relay := NewRelay(repository, transport, &stringCodec{}, RelayConfig{Locker: &fakeLocker{lock: &fakeLock{acquireErr: refusal}}})

    published, runErr := relay.RunOnce(relayTestRuntime())
    if false == errors.Is(runErr, refusal) || 0 != published || 0 != len(transport.sent) || 0 != len(repository.claimLimits) {
        t.Fatalf("expected the locker's failure as the run's error and no claim, got %d %v", published, runErr)
    }
}

type countingTransport struct {
    fakeTransport
    mutex sync.Mutex
    sends map[any]int
}

func (instance *countingTransport) Send(_ containercontract.Runtime, envelope messagebuscontract.Envelope) error {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    instance.sends[envelope.Message()]++

    return nil
}

func TestRelay_TwoRelaysDrainingOpenOverTheStoreNeverSendARowTwiceOnEitherDialect(t *testing.T) {
    for _, live := range liveSchemaDialects() {
        t.Run(live.name, func(t *testing.T) {
            database := live.database(t)
            ctx := context.Background()

            const tableName = "melody_outbox_relay_fail_open"

            dropTable := func() {
                if _, dropErr := database.DB.ExecContext(ctx, strings.Replace(live.dropStatement, "%s", tableName, 1)); nil != dropErr {
                    t.Fatalf("drop %s: %v", tableName, dropErr)
                }
            }

            dropTable()
            t.Cleanup(dropTable)

            store := NewStore(database, &stringCodec{}, StoreConfig{TableName: tableName})
            if schemaErr := store.EnsureSchema(outboxTestRuntime(ctx)); nil != schemaErr {
                t.Fatalf("ensure schema: %v", schemaErr)
            }

            for id := 1; id <= 200; id++ {
                if enqueueErr := store.Enqueue(outboxTestRuntime(ctx), database, fmt.Sprintf("row-%d", id), EnqueueOptions{}); nil != enqueueErr {
                    t.Fatalf("enqueue: %v", enqueueErr)
                }
            }

            transport := &countingTransport{sends: map[any]int{}}
            unreachableConfig := func() RelayConfig {
                return RelayConfig{Locker: &fakeLocker{createErr: exception.MarkInfrastructureFailure(errors.New("the locker is unreachable"))}, LockerFailureOpen: true, BatchSize: bound.Of(7)}
            }

            relays := []*Relay{
                NewRelay(store, transport, &stringCodec{}, unreachableConfig()),
                NewRelay(store, transport, &stringCodec{}, unreachableConfig()),
            }

            var waitGroup sync.WaitGroup
            for _, relay := range relays {
                waitGroup.Add(1)
                go func() {
                    defer waitGroup.Done()

                    for {
                        published, runErr := relay.RunOnce(relayTestRuntime())
                        if nil != runErr {
                            t.Errorf("expected no run error, got %v", runErr)
                            return
                        }

                        if 0 == published {
                            return
                        }
                    }
                }()
            }

            waitGroup.Wait()

            if 200 != len(transport.sends) {
                t.Fatalf("expected every row sent, got %d", len(transport.sends))
            }

            for message, count := range transport.sends {
                if 1 != count {
                    t.Fatalf("expected %v sent once, got %d", message, count)
                }
            }
        })
    }
}

func TestRelay_ARunCancelledBetweenTwoRowsReleasesTheRowsNotReached(t *testing.T) {
    runContext, cancel := context.WithCancel(context.Background())
    defer cancel()

    repository := &fakeRepository{due: []Pending{
        {Id: 1, TypeName: "string", Payload: []byte("a"), ClaimToken: "batch-token"},
        {Id: 2, TypeName: "string", Payload: []byte("b"), ClaimToken: "batch-token"},
        {Id: 3, TypeName: "string", Payload: []byte("c"), ClaimToken: "batch-token"},
    }}

    published, runErr := NewRelay(repository, &cancellingTransport{cancel: cancel}, &stringCodec{}, RelayConfig{}).RunOnce(runtime.NewRun(runContext, container.NewContainer(container.ContainerConfig{}).NewScope()))
    if 1 != published || nil == runErr || false == errors.Is(runErr, context.Canceled) {
        t.Fatalf("expected one row published and the cancellation answered, got %d and %v", published, runErr)
    }

    if 1 != len(repository.releases) || false == reflect.DeepEqual([]int64{2, 3}, repository.releases[0].ids) {
        t.Fatalf("expected rows 2 and 3 released at once, got %+v", repository.releases)
    }
}

func TestRelay_AMarkedFailureWhoseProbeAnswersNoVerdictStaysAnOutage(t *testing.T) {
    for name, transport := range map[string]*fakeTransport{
        "a probe whose send panics":              {unavailableFor: map[any]bool{"oversize": true}, panicFor: map[any]bool{"probe": true}},
        "a probe on a transport that is closing": {unavailableFor: map[any]bool{"oversize": true}, closingFor: map[any]bool{"probe": true}},
    } {
        repository := &fakeRepository{due: []Pending{
            {Id: 7, TypeName: "string", Payload: []byte("oversize"), Attempts: 0},
            {Id: 8, TypeName: "string", Payload: []byte("probe"), Attempts: 0},
        }}

        relay := NewRelay(repository, transport, &stringCodec{}, RelayConfig{MaxAttempts: bound.Of(4)})
        _, _ = relay.RunOnce(relayTestRuntimeWithLogger(&recordingLogger{}))

        handedBackUncharged := false
        for _, call := range repository.calls {
            if 7 == call.id && "reschedule" == call.kind && 0 != call.attempts {
                t.Fatalf("%s: expected the marked first row handed back uncharged, got %+v", name, repository.calls)
            }

            if 7 == call.id && "uncharged" == call.kind {
                handedBackUncharged = true
            }
        }

        if false == handedBackUncharged {
            t.Fatalf("%s: expected the marked first row handed back uncharged, got %+v", name, repository.calls)
        }
    }
}

func TestRelay_AResolutionWriteWhoseClaimWasLostIsNeitherReportedNorAFailureAndTheBatchContinues(t *testing.T) {
    lostClaim := exception.NewError(ErrClaimLost.Error(), nil, ErrClaimLost)

    for _, deadLettered := range []bool{false, true} {
        logger := &recordingLogger{}
        repository := &fakeRepository{
            due: []Pending{
                {Id: 1, TypeName: "string", Payload: []byte("a"), Attempts: 0},
                {Id: 2, TypeName: "string", Payload: []byte("b"), Attempts: 0},
            },
            markDeadErr:   lostClaim,
            rescheduleErr: lostClaim,
        }

        config := RelayConfig{}
        if true == deadLettered {
            config.MaxAttempts = bound.Of(1)
        }

        relay := NewRelay(repository, &fakeTransport{fail: true}, &stringCodec{}, config)

        if _, runErr := relay.RunOnce(relayTestRuntimeWithLogger(logger)); nil != runErr {
            t.Fatalf("expected a lost claim to be no failure of the run (dead-lettered %v), got %v", deadLettered, runErr)
        }

        for _, record := range logger.records {
            if "outbox message dead-lettered" == record.message || "outbox message send failed" == record.message {
                t.Fatalf("expected no record for a row another instance holds (dead-lettered %v), got %v", deadLettered, record)
            }
        }

        if 2 != len(repository.calls) || int64(2) != repository.calls[1].id {
            t.Fatalf("expected the batch to go on to the second row (dead-lettered %v), got %+v", deadLettered, repository.calls)
        }
    }
}

type markSentLostClaimRepository struct {
    fakeRepository
}

func (instance *markSentLostClaimRepository) MarkSent(_ containercontract.Runtime, id int64, _ string, _ MarkSentOptions) error {
    instance.calls = append(instance.calls, repoCall{kind: "sent", id: id})

    return exception.NewError(ErrClaimLost.Error(), nil, ErrClaimLost)
}

func TestRelay_AMarkSentWhoseClaimWasLostCountsThePublishAndIsNoFailure(t *testing.T) {
    repository := &markSentLostClaimRepository{fakeRepository{due: []Pending{
        {Id: 1, TypeName: "string", Payload: []byte("a")},
        {Id: 2, TypeName: "string", Payload: []byte("b")},
    }}}

    published, runErr := NewRelay(repository, &fakeTransport{}, &stringCodec{}, RelayConfig{}).RunOnce(relayTestRuntime())
    if nil != runErr || 2 != published || 2 != len(repository.calls) {
        t.Fatalf("expected both rows published with no failure, got %d published, %v, calls %+v", published, runErr, repository.calls)
    }
}

type cyclicMarkSentRepository struct {
    fakeRepository
}

func (instance *cyclicMarkSentRepository) MarkSent(_ containercontract.Runtime, _ int64, _ string, _ MarkSentOptions) error {
    return newCyclicChainError()
}

func TestRelay_ReturnsOnACyclicChainFromTheTransportOrTheRepository(t *testing.T) {
    due := func() []Pending { return []Pending{{Id: 1, TypeName: "string", Payload: []byte("a")}} }

    for name, testCase := range map[string]struct {
        repository Repository
        transport  messagebuscontract.Transport
        attempts   int
    }{
        "a send":            {repository: &fakeRepository{due: due()}, transport: &failingCauseTransport{cause: newCyclicChainError()}, attempts: 3},
        "a record of sent":  {repository: &cyclicMarkSentRepository{fakeRepository{due: due()}}, transport: &fakeTransport{}, attempts: 3},
        "a reschedule":      {repository: &fakeRepository{due: due(), rescheduleErr: newCyclicChainError()}, transport: &fakeTransport{fail: true}, attempts: 3},
        "an uncharged move": {repository: &fakeRepository{due: due(), rescheduleErr: newCyclicChainError()}, transport: &fakeTransport{unavailable: true}, attempts: 3},
        "a dead letter":     {repository: &fakeRepository{due: due(), markDeadErr: newCyclicChainError()}, transport: &fakeTransport{fail: true}, attempts: 1},
    } {
        t.Run(name, func(t *testing.T) {
            assertReturnsOnACyclicChain(t, func() {
                _, _ = NewRelay(testCase.repository, testCase.transport, &stringCodec{}, RelayConfig{MaxAttempts: bound.Of(testCase.attempts)}).RunOnce(relayTestRuntime())
            })
        })
    }
}

type narrowErrorRepository struct {
    *fakeRepository
    resolved []string
}

func (instance *narrowErrorRepository) judge(lastError string) error {
    for _, character := range lastError {
        if utf8.RuneSelf <= character {
            return errors.New("Error 1366 (HY000): Incorrect string value")
        }
    }

    instance.resolved = append(instance.resolved, lastError)

    return nil
}

func (instance *narrowErrorRepository) Reschedule(_ containercontract.Runtime, _ int64, _ string, options RescheduleOptions) error {
    return instance.judge(options.LastError)
}

func (instance *narrowErrorRepository) MarkDead(_ containercontract.Runtime, _ int64, _ string, options MarkDeadOptions) error {
    return instance.judge(options.LastError)
}

func TestRelay_AnErrorTextTheColumnCannotHoldIsWrittenInAscii(t *testing.T) {
    for name, testCase := range map[string]struct {
        cause       error
        maxAttempts int
    }{
        "rescheduled":   {cause: errors.New("coada Știri e plină"), maxAttempts: 3},
        "dead":          {cause: errors.New("coada Știri e plină"), maxAttempts: 1},
        "handed back":   {cause: exception.MarkInfrastructureFailure(errors.New("coada Știri e plină")), maxAttempts: 3},
    } {
        t.Run(name, func(t *testing.T) {
            repository := &narrowErrorRepository{fakeRepository: &fakeRepository{due: []Pending{{Id: 1, TypeName: "string", Payload: []byte("x")}, {Id: 2, TypeName: "string", Payload: []byte("y")}}}}
            relay := NewRelay(repository, &failingCauseTransport{cause: testCase.cause}, &stringCodec{}, RelayConfig{MaxAttempts: bound.Of(testCase.maxAttempts)})

            _, runErr := relay.RunOnce(relayTestRuntime())
            if 2 != len(repository.resolved) || false == strings.Contains(repository.resolved[0], "coada ?tiri e plin?") {
                t.Fatalf("expected both rows resolved in ascii, got %q and %v", repository.resolved, runErr)
            }
        })
    }
}

type cutWriteRepository struct {
    *fakeRepository
    writes int
}

func (instance *cutWriteRepository) Reschedule(_ containercontract.Runtime, _ int64, _ string, _ RescheduleOptions) error {
    instance.writes++

    return errors.New("invalid connection")
}

func TestRelay_AResolutionWriteThatFailedForAnotherReasonIsNotRepeated(t *testing.T) {
    repository := &cutWriteRepository{fakeRepository: &fakeRepository{due: []Pending{{Id: 1, TypeName: "string", Payload: []byte("x")}}}}
    relay := NewRelay(repository, &failingCauseTransport{cause: errors.New("coada Știri e plină")}, &stringCodec{}, RelayConfig{})

    _, runErr := relay.RunOnce(relayTestRuntime())
    if 1 != repository.writes || nil == runErr {
        t.Fatalf("expected one write and its failure answered, got %d and %v", repository.writes, runErr)
    }
}

type typedNilError struct{ text string }

func (instance *typedNilError) Error() string { return instance.text }

type unrenderableError struct{ inner error }

func (instance unrenderableError) Error() string { return "send: " + instance.inner.Error() }

type answeringTransport struct {
    *fakeTransport
    answer error
}

func (instance answeringTransport) Send(runtimeInstance containercontract.Runtime, envelope messagebuscontract.Envelope) error {
    _ = instance.fakeTransport.Send(runtimeInstance, envelope)

    return instance.answer
}

func TestRelay_ATypedNilSendErrorIsAMessageSent(t *testing.T) {
    var typedNil *typedNilError
    repository := &fakeRepository{due: []Pending{{Id: 1, TypeName: "string", Payload: []byte("hello")}}}
    relay := NewRelay(repository, answeringTransport{fakeTransport: &fakeTransport{}, answer: typedNil}, &stringCodec{}, RelayConfig{})

    published, runErr := relay.RunOnce(relayTestRuntime())
    if nil != runErr || 1 != published {
        t.Fatalf("expected the message published, got %d, %v", published, runErr)
    }
}

func TestRelay_ASendErrorWhoseTextPanicsIsChargedToItsRow(t *testing.T) {
    repository := &fakeRepository{due: []Pending{{Id: 1, TypeName: "string", Payload: []byte("a")}, {Id: 2, TypeName: "string", Payload: []byte("b")}}}
    relay := NewRelay(repository, answeringTransport{fakeTransport: &fakeTransport{}, answer: unrenderableError{}}, &stringCodec{}, RelayConfig{})

    if _, runErr := relay.RunOnce(relayTestRuntime()); nil != runErr {
        t.Fatalf("unexpected run error: %v", runErr)
    }

    if 2 != len(repository.calls) {
        t.Fatalf("expected both rows resolved, got %+v", repository.calls)
    }
}

type typedNilDecodeCodec struct{ *stringCodec }

func (instance typedNilDecodeCodec) Decode(typeName string, payload []byte) (any, error) {
    var failure *typedNilError
    message, _ := instance.stringCodec.Decode(typeName, payload)

    return message, failure
}

func TestRelay_ATypedNilDecodeErrorIsAMessageDecoded(t *testing.T) {
    transport := &fakeTransport{}
    repository := &fakeRepository{due: []Pending{{Id: 1, TypeName: "string", Payload: []byte("a")}}}

    published, runErr := NewRelay(repository, transport, typedNilDecodeCodec{&stringCodec{}}, RelayConfig{}).RunOnce(relayTestRuntime())
    if nil != runErr || 1 != published || 1 != len(transport.sent) {
        t.Fatalf("expected the message published, got %d, %v, %v", published, transport.sent, runErr)
    }
}

type cuttingTransport struct {
    *fakeTransport
    cut context.CancelFunc
}

func (instance cuttingTransport) Send(containercontract.Runtime, messagebuscontract.Envelope) error {
    instance.cut()

    return unrenderableError{}
}

func TestRelay_ACutSendWhoseErrorTextPanicsHandsTheRowBack(t *testing.T) {
    ctx, cancel := context.WithCancel(context.Background())
    defer cancel()
    repository := &fakeRepository{due: []Pending{{Id: 1, TypeName: "string", Payload: []byte("a")}}}

    _, runErr := NewRelay(repository, cuttingTransport{fakeTransport: &fakeTransport{}, cut: cancel}, &stringCodec{}, RelayConfig{}).RunOnce(runtime.WithContext(relayTestRuntime(), ctx))
    if nil == runErr || 1 != len(repository.calls) {
        t.Fatalf("expected the row handed back under an error, got %+v, %v", repository.calls, runErr)
    }
}

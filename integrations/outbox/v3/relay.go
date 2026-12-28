package outbox

import (
    "context"
    "errors"
    "fmt"
    "math"
    "reflect"
    "runtime/debug"
    "slices"
    "strconv"
    "strings"
    "time"
    "unicode/utf8"

    "github.com/precision-soft/melody/v3/exception"
    exceptioncontract "github.com/precision-soft/melody/v3/exception/contract"
    lockcontract "github.com/precision-soft/melody/v3/lock/contract"
    "github.com/precision-soft/melody/v3/logging"
    loggingcontract "github.com/precision-soft/melody/v3/logging/contract"
    "github.com/precision-soft/melody/v3/messagebus"
    messagebuscontract "github.com/precision-soft/melody/v3/messagebus/contract"
    "github.com/precision-soft/melody/v3/runtime"
    runtimecontract "github.com/precision-soft/melody/v3/runtime/contract"
)

const (
    defaultLockName          = "melody:outbox:relay"
    defaultLockTtl           = 30 * time.Second
    defaultVisibilityTimeout = 5 * time.Minute
    defaultBatchSize         = 100
    defaultMaxAttempts       = 12
    defaultInitialBackoff    = 15 * time.Second
    defaultMaxBackoff        = 10 * time.Minute
    defaultBackoffFactor     = 2.0

    /* maximumBatchSize bounds one claim on both doors that take a batch size — the relay's BatchSize and the store's ClaimDueMessages limit; far above any sensible drain and far below what a mistyped configuration could ask a slice pre-allocation for. */
    maximumBatchSize = 100000
)

/* the lease release must not ride the run context: a signal cancels it before the relay unwinds, the backend never sees the delete and the lease survives its whole LockTtl — during which every other replica's RunOnce returns without draining anything. */
const lockReleaseTimeout = 5 * time.Second

/* defaultMaxDeliveryAttemptsFactor multiplies the resolved MaxAttempts to derive the default MaxDeliveryAttempts when one is not configured, leaving generous head-room above the send-failure retry path so only a genuinely stuck (crash-poison) row trips the claim cap. */
const defaultMaxDeliveryAttemptsFactor = 2

/* RelayConfig configures the outbox relay — the loop that drains pending rows to the message transport with retry, exponential backoff and a dead-letter terminal state. Every batch is claimed atomically (FOR UPDATE SKIP LOCKED), so two instances do not claim the same row while its VisibilityTimeout holds, even without a Locker; the relay stays at-least-once — a send still running when the timeout lapses, or a crash between the send and MarkSent, lets the row be claimed and published again —, and this requires a backend that supports SELECT … FOR UPDATE SKIP LOCKED (PostgreSQL, or MySQL 8+). A Locker is still useful as an additional optimization: supply one (for example the Redis locker) so only one instance does any work at a time in a multi-instance deployment. */
type RelayConfig struct {
    Repository Repository

    /* Transport is what every row is published through. The relay only sends through it and never closes it: on the module's prebuilt path the composition root registers the transport with the container — through messagebus.RegisterTransports, or as a service of its own — so the container's ordered teardown closes it, and on the factory path the factory resolves a container-owned one, as ModuleConfig says. A transport that is neither closes with the process, abruptly. */
    Transport messagebuscontract.Transport

    Codec MessageCodec

    Locker lockcontract.Locker

    LockName string

    LockTtl time.Duration

    /* VisibilityTimeout is how long a claimed (in-flight) row stays hidden from other claimers before it re-surfaces — the safety net that recovers rows an instance claimed but crashed before resolving. It must comfortably exceed the time to drain one batch; defaults to defaultVisibilityTimeout. */
    VisibilityTimeout time.Duration

    BatchSize int

    MaxAttempts int

    /* MaxDeliveryAttempts caps how many delivery attempts the relay records for a single row (RecordDeliveryAttempt, once per row it reaches after a claim) before it is dead-lettered as poison, regardless of whether its sends ever returned an error. It is the safety net for a row that crashes (or hangs past the visibility timeout) the relay between claim and resolve: such a row's send-failure attempt count never advances, so without this cap it would re-surface forever and never reach MaxAttempts. It must exceed MaxAttempts because every recorded attempt — including a normal retry's — counts toward it: a value at or below MaxAttempts, an unset zero included, is raised to defaultMaxDeliveryAttemptsFactor * MaxAttempts, saturating at math.MaxInt. */
    MaxDeliveryAttempts int

    InitialBackoff time.Duration

    MaxBackoff time.Duration

    BackoffFactor float64
}

func NewRelay(config RelayConfig) *Relay {
    if nil == config.Repository {
        exception.Panic(exception.NewError("outbox relay repository is nil", nil, nil))
    }

    if nil == config.Transport {
        exception.Panic(exception.NewError("outbox relay transport is nil", nil, nil))
    }

    if nil == config.Codec {
        exception.Panic(exception.NewError("outbox relay codec is nil", nil, nil))
    }

    resolved := config
    if "" == resolved.LockName {
        resolved.LockName = defaultLockName
    }
    if 0 >= resolved.LockTtl {
        resolved.LockTtl = defaultLockTtl
    }
    if 0 >= resolved.VisibilityTimeout {
        resolved.VisibilityTimeout = defaultVisibilityTimeout
    }
    if 0 >= resolved.BatchSize {
        resolved.BatchSize = defaultBatchSize
    }
    /* the upper clamp is the twin of the zero clamp: the batch size flows into a slice pre-allocation, so an oversized configuration would panic the relay before any query, beyond the reach of the command's error-driven loop */
    if maximumBatchSize < resolved.BatchSize {
        resolved.BatchSize = maximumBatchSize
    }
    if 0 >= resolved.MaxAttempts {
        resolved.MaxAttempts = defaultMaxAttempts
    }
    /* MaxDeliveryAttempts must exceed MaxAttempts: every send-failure retry re-claims the row and so counts toward it, so a value at or below MaxAttempts (including an unset zero) would dead-letter a normally-retrying row as poison after its first re-claim. Raise such a value to the default head-room rather than silently breaking the retry path. */
    if resolved.MaxDeliveryAttempts <= resolved.MaxAttempts {
        /* guard against int overflow: a MaxAttempts large enough that defaultMaxDeliveryAttemptsFactor * MaxAttempts wraps past math.MaxInt would produce a NEGATIVE MaxDeliveryAttempts, and then every row's first delivery (deliveryAttempts 1) would exceed it and be dead-lettered as poison. Saturate to math.MaxInt in that corner instead — still strictly above MaxAttempts, so the invariant holds without data loss. */
        if resolved.MaxAttempts > math.MaxInt/defaultMaxDeliveryAttemptsFactor {
            resolved.MaxDeliveryAttempts = math.MaxInt
        } else {
            resolved.MaxDeliveryAttempts = defaultMaxDeliveryAttemptsFactor * resolved.MaxAttempts
        }
    }
    if 0 >= resolved.InitialBackoff {
        resolved.InitialBackoff = defaultInitialBackoff
    }
    if 0 >= resolved.MaxBackoff {
        resolved.MaxBackoff = defaultMaxBackoff
    }
    if 1 > resolved.BackoffFactor {
        resolved.BackoffFactor = defaultBackoffFactor
    }

    return &Relay{config: resolved}
}

type Relay struct {
    config RelayConfig
}

/* RunOnce drains one batch of due messages and returns how many were published; when a Locker is configured and another instance holds the lease, it returns 0. The lease is an optimisation: every claimed row carries this run's claim token, so a lease lost mid-batch hands no claimed row to the new holder, and the batch is drained to its end, or to a failed send, with the refresh failure reported after it. A repository failure mid-batch ends the run where it happened, and the visibility timeout re-surfaces the unreached rows. A failed send ends the batch too: the relay cannot tell a transport outage from a message the broker refused, and going on would charge every batch-mate an attempt on every pass of an outage, so the failed row alone is charged and the unreached rows are handed back uncharged, held until the failed row is tried again: the lowest id comes first in every claim, so through an outage that row is the only one charged, pass after pass. */
func (instance *Relay) RunOnce(runtimeInstance runtimecontract.Runtime) (int, error) {
    release, refresh, acquired, lockErr := instance.acquireLease(runtimeInstance)
    if nil != lockErr {
        return 0, lockErr
    }

    if false == acquired {
        return 0, nil
    }

    defer release()

    /* a large batch can outlive the lock ttl, so the lease is refreshed twice per ttl as work progresses. The cadence is anchored at acquisition, before the claim, since the lease's clock started there and a blocked claim consumes its lifetime */
    refreshInterval := instance.config.LockTtl / 2
    lastRefresh := time.Now()

    ctx := runtimeInstance.Context()

    due, dueErr := instance.config.Repository.ClaimDueMessages(ctx, instance.config.BatchSize, instance.config.VisibilityTimeout)
    if nil != dueErr {
        return 0, dueErr
    }

    published := 0

    var refreshErr error
    /* keepLease runs before every row the batch reaches and before every row a failed send hands back, since either stretch can outlive the lease */
    keepLease := func() {
        if nil == refreshErr && 0 < refreshInterval && time.Since(lastRefresh) >= refreshInterval {
            if failure := refresh(runtimeInstance); nil != failure {
                /* the lease could not be extended — lost to another holder, or a backend error. The rows of this batch are fenced by their claim token, so the new holder cannot claim them and draining them alongside it publishes nothing twice; the refresh is not tried again, and the failure is reported after the batch. */
                refreshErr = failure
            } else {
                lastRefresh = time.Now()
            }
        }
    }

    for index, pending := range due {
        keepLease()

        /* the count follows the broker, not the bookkeeping: a message whose send succeeded but whose MarkSent failed was still published, so it is counted before the error is surfaced */
        delivered, failure, deliverErr := instance.deliver(runtimeInstance, pending)
        if true == delivered {
            published++
        }

        if nil != deliverErr {
            return published, instance.batchFailureOutcome(deliverErr, refreshErr)
        }

        if nil != failure {
            if holdErr := instance.holdUnreached(ctx, pending.Id, *failure, due[index+1:], keepLease); nil != holdErr {
                return published, instance.batchFailureOutcome(holdErr, refreshErr)
            }

            break
        }
    }

    if nil != refreshErr {
        return published, exception.NewError(
            "outbox relay lease refresh failed - the claimed batch was drained under its claim tokens, to its end or to a failed send",
            exceptioncontract.Context{"lock": instance.config.LockName},
            refreshErr,
        )
    }

    return published, nil
}

/* batchFailureOutcome reports the repository failure that ended a batch; when the lease was lost earlier in the batch, the refresh failure travels in the context so neither is dropped, while the repository failure stays the cause — it is the one the command's loop classifies, and a cancellation that explains it has to stay reachable through errors.Is. */
func (instance *Relay) batchFailureOutcome(deliverErr error, refreshErr error) error {
    if nil == refreshErr {
        return deliverErr
    }

    return exception.NewError(
        "outbox relay batch failed after its lease refresh had already failed",
        exceptioncontract.Context{
            "lock":         instance.config.LockName,
            "refreshError": errorText(refreshErr),
        },
        deliverErr,
    )
}

/* runContained runs one step of a delivery, the codec's decode, the transport's send or the logger's record of a contained panic, and hands back the panic it raised as an error, so the row is charged for what its collaborator did instead of the relay dying on it at every claim. A panic value that is not an error is rendered into the message, which last_error and the log record carry. */
func runContained(step func()) (recoveredErr error) {
    recoveredErr, _ = runContainedWithStack(step)

    return recoveredErr
}

/* runContainedWithStack is runContained answering, beside the panic, the stack it was raised on, taken inside the recover where the panicking frames are still on it */
func runContainedWithStack(step func()) (recoveredErr error, panicStack string) {
    defer func() {
        recovered := recover()
        if nil == recovered {
            return
        }

        panicStack = string(debug.Stack())

        recoveredErr = exception.PanicCause(recovered)
        if nil == recoveredErr {
            recoveredErr = fmt.Errorf("panicked with a value that is not an error: %v", recovered)
        }
    }()

    step()

    return nil, ""
}

/* reportContainedPanic writes a contained panic to the runtime's logger with the stack it was raised on, which stays out of last_error, under the same containment, since the logger is one of the collaborators that can panic. The row's last_error carries the same cause, and RunOnce reports nothing for a row it resolved, so this record is the panic's only trace in the process log. */
func (instance *Relay) reportContainedPanic(runtimeInstance runtimecontract.Runtime, id int64, phase string, panicErr error, panicStack string) {
    logger := logging.LoggerFromRuntime(runtimeInstance)
    if nil == logger {
        return
    }

    _ = runContained(func() {
        logger.Error(
            "outbox delivery panicked",
            exception.LogContext(
                panicErr,
                exceptioncontract.Context{
                    "id":         id,
                    "phase":      phase,
                    "panicStack": panicStack,
                },
            ),
        )
    })
}

/* failedSend is a send the transport refused: its cause, and when the row is tried again — or would have been, for a row the failure dead-lettered */
type failedSend struct {
    cause   error
    retryAt time.Time
}

/* holdUnreached hands the rows a failed send left unreached back to the pending state with their attempts unchanged, available again when the failed row is tried, each write on a context of its own like a resolution: they were claimed but never tried, so they are charged nothing, and their last_error names the row whose failed send held them. The lease is kept before every write, as before every row the batch reaches. A write that fails, or a cancellation of the run, ends the hold, and the rows not handed back re-surface after the visibility timeout. */
func (instance *Relay) holdUnreached(ctx context.Context, failedId int64, failure failedSend, unreached []Pending, keepLease func()) error {
    if 0 == len(unreached) {
        return nil
    }

    heldError := storedLastError("held behind outbox row "+strconv.FormatInt(failedId, 10)+", whose send failed: ", failure.cause)

    for _, held := range unreached {
        /* a cancelled run stops handing rows back: each write runs detached and bounded, so a signal would otherwise wait out one write per remaining row, and a row left claimed costs no more than the visibility timeout every interrupted batch already pays */
        if cancelErr := ctx.Err(); nil != cancelErr {
            return exception.NewError(
                "outbox relay hold interrupted by the run's cancellation - the rows not handed back re-surface after the visibility timeout",
                exceptioncontract.Context{"failedId": failedId},
                cancelErr,
            )
        }

        keepLease()

        holdErr := instance.resolveNaming(ctx, heldError, func(resolutionContext context.Context, lastError string) error {
            return instance.config.Repository.Reschedule(resolutionContext, held.Id, held.Attempts, failure.retryAt, lastError, held.ClaimToken)
        })
        if nil != holdErr {
            return exception.NewError(
                "outbox relay hold write failed after a failed send - the rows not handed back re-surface after the visibility timeout",
                exceptioncontract.Context{"failedId": failedId, "heldId": held.Id},
                holdErr,
            )
        }
    }

    return nil
}

/* reportFailedSend writes one ERROR naming a row whose send the transport refused, under the same containment as every other record: the row's last_error carries the cause, and RunOnce reports nothing for a row it resolved, so without this record a broker outage leaves no trace in the process log. It is written once the row's resolution is, and the batch ends at the failed send, so a pass writes at most one such record. */
func (instance *Relay) reportFailedSend(runtimeInstance runtimecontract.Runtime, pending Pending, attempts int, sendErr error, logContext exceptioncontract.Context) {
    logger := logging.LoggerFromRuntime(runtimeInstance)
    if nil == logger {
        return
    }

    logContext["id"] = pending.Id
    logContext["type"] = pending.TypeName
    logContext["attempts"] = attempts
    logContext["maxAttempts"] = instance.config.MaxAttempts

    _ = runContained(func() {
        logger.Error("outbox message send failed", exception.LogContext(sendErr, logContext))
    })
}

/* deliver publishes one claimed row and resolves it, and answers, beside whether the broker took it, the failed send when the transport refused it, which ends the batch. The codec's decode and the transport's send run contained: a panic in either is charged to the row as the failure the collaborator would have returned — a decode panic dead-letters the row like a decode error and the batch goes on, a send panic takes the retry path like a send error and ends the batch — with the panic in last_error and a record in the process log. The repository's own calls stay uncontained, since a resolution after a repository panic would go to the same repository. */
func (instance *Relay) deliver(runtimeInstance runtimecontract.Runtime, pending Pending) (delivered bool, failure *failedSend, err error) {
    ctx := runtimeInstance.Context()

    /* record this delivery attempt — and persist it — before decoding or sending, either of which can hang the relay. Charging the attempt per row at this point (rather than to the whole batch at claim time) means a row that keeps hanging advances only its own poison counter; a batch-mate the relay never reaches is never charged an attempt it never received, so it is never falsely dead-lettered. */
    deliveryAttempts, claimed, recordErr := instance.config.Repository.RecordDeliveryAttempt(ctx, pending.Id, pending.ClaimToken)
    if nil != recordErr {
        return false, nil, recordErr
    }

    if false == claimed {
        /* the row's claim lapsed (visibility timeout) and another instance owns it now; skip it rather than publish alongside the new owner. */
        return false, nil, nil
    }

    if deliveryAttempts > instance.config.MaxDeliveryAttempts {
        /* the row has been delivered more times than the delivery cap without ever resolving. A row that merely fails to send is dead-lettered by the send-failure path at MaxAttempts, so exceeding the (larger) delivery cap means it keeps crashing or hanging the relay between the recorded attempt and resolve — its send-failure attempts never advance. Dead-letter it as poison so it cannot re-surface forever. */
        return false, nil, instance.markDead(runtimeInstance, pending, pending.Attempts, "exceeded max delivery attempts (poison crashing the relay between claim and resolve)")
    }

    var message any
    var decodeErr error
    decodePanic, decodePanicStack := runContainedWithStack(func() {
        message, decodeErr = instance.config.Codec.Decode(pending.TypeName, pending.Payload)
    })
    if nil != decodePanic {
        instance.reportContainedPanic(runtimeInstance, pending.Id, "decode", decodePanic, decodePanicStack)

        storedError := storedLastError("panic: decode: ", decodePanic)

        return false, nil, resolutionWriteOutcome(
            instance.markDead(runtimeInstance, pending, pending.Attempts, storedError),
            storedError,
        )
    }

    if nil != decodeErr && false == isTypedNil(decodeErr) {
        /* an undecodable row is poison and can never succeed, so it goes straight to the dead state rather than being retried forever */
        storedError := storedLastError("decode: ", decodeErr)

        return false, nil, resolutionWriteOutcome(
            instance.markDead(runtimeInstance, pending, pending.Attempts, storedError),
            storedError,
        )
    }

    /* stamp the outbox row id as the message id so the transport can carry it (for example as the AMQP message id) and a consumer can deduplicate: the outbox is at-least-once (a transport success followed by a crash before MarkSent redelivers the row), so the same logical message must always publish under the same id. */
    envelope := messagebus.NewEnvelope(message, messagebus.MessageIdStamp{MessageId: outboxMessageId(pending.Id)})

    var sendErr error
    sendPanic, sendPanicStack := runContainedWithStack(func() {
        sendErr = instance.config.Transport.Send(runtimeInstance, envelope)
        /* a typed nil is a message sent */
        if true == isTypedNil(sendErr) {
            sendErr = nil
        }
    })

    storedErrorPrefix := ""
    if nil != sendPanic {
        instance.reportContainedPanic(runtimeInstance, pending.Id, "send", sendPanic, sendPanicStack)

        sendErr = sendPanic
        storedErrorPrefix = "panic: "
    }

    if nil == sendErr {
        return true, nil, instance.resolve(ctx, func(resolutionContext context.Context) error {
            return instance.config.Repository.MarkSent(resolutionContext, pending.Id, pending.ClaimToken)
        })
    }

    storedError := storedLastError(storedErrorPrefix, sendErr)

    attempts := pending.Attempts + 1
    if attempts >= instance.config.MaxAttempts {
        deadErr := resolutionWriteOutcome(
            instance.markDead(runtimeInstance, pending, attempts, storedError),
            storedError,
        )

        /* the record follows the resolution, as markDead's own does: a row whose write failed stays claimed, and the record would name a state it never reached; a contained send panic already wrote its own record, with the stack */
        if nil == deadErr && nil == sendPanic {
            instance.reportFailedSend(runtimeInstance, pending, attempts, sendErr, exceptioncontract.Context{"deadLettered": true})
        }

        return false, &failedSend{cause: sendErr, retryAt: time.Now().Add(instance.nextBackoff(attempts))}, deadErr
    }

    availableAt := time.Now().Add(instance.nextBackoff(attempts))

    rescheduleErr := resolutionWriteOutcome(
        instance.resolveNaming(ctx, storedError, func(resolutionContext context.Context, lastError string) error {
            return instance.config.Repository.Reschedule(resolutionContext, pending.Id, attempts, availableAt, lastError, pending.ClaimToken)
        }),
        storedError,
    )

    if nil == rescheduleErr && nil == sendPanic {
        instance.reportFailedSend(runtimeInstance, pending, attempts, sendErr, exceptioncontract.Context{"availableAt": availableAt})
    }

    return false, &failedSend{cause: sendErr, retryAt: availableAt}, rescheduleErr
}

/* resolutionTimeout bounds one resolution write, which runs on a context of its own */
const resolutionTimeout = 5 * time.Second

/* resolve runs a resolution write — sent, rescheduled or dead — on a context the run's cancellation does not reach, bounded by resolutionTimeout: a SIGTERM landing between a send and its mark would otherwise fail the mark, and the row the transport already published would come back after the visibility timeout and publish again. */
func (instance *Relay) resolve(ctx context.Context, write func(resolutionContext context.Context) error) error {
    resolutionContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), resolutionTimeout)
    defer cancel()

    return write(resolutionContext)
}

/* refusesTheText answers whether the server refused a character: mysql error 1366, or postgres 22P05 for one its encoding lacks */
func refusesTheText(writeErr error) bool {
    return nil != writeErr && slices.ContainsFunc(exception.BuildCauseChain(writeErr, 8), func(link string) bool {
        return true == strings.Contains(link, "Error 1366") || true == strings.Contains(link, "22P05")
    })
}

/* resolveNaming is resolve for a write that carries an error text: a last_error column of a narrow character set refuses the text and the row's resolution with it, so a refused write is made once more in ascii */
func (instance *Relay) resolveNaming(ctx context.Context, lastError string, write func(resolutionContext context.Context, lastError string) error) error {
    writeErr := instance.resolve(ctx, func(resolutionContext context.Context) error {
        return write(resolutionContext, lastError)
    })

    asciiError := strings.Map(func(character rune) rune {
        if utf8.RuneSelf <= character {
            return '?'
        }

        return character
    }, lastError)

    if false == refusesTheText(writeErr) || asciiError == lastError {
        return writeErr
    }

    return instance.resolve(ctx, func(resolutionContext context.Context) error {
        return write(resolutionContext, asciiError)
    })
}

/* markDead dead-letters a row through resolve and, once it is marked, writes one WARNING naming it with the stored error: the row left the at-least-once path, and last_error is otherwise its only trace. The record runs contained, since the logger is the application's collaborator. */
func (instance *Relay) markDead(runtimeInstance runtimecontract.Runtime, pending Pending, attempts int, storedError string) error {
    markErr := instance.resolveNaming(runtimeInstance.Context(), storedError, func(resolutionContext context.Context, lastError string) error {
        return instance.config.Repository.MarkDead(resolutionContext, pending.Id, attempts, lastError, pending.ClaimToken)
    })
    if nil != markErr {
        return markErr
    }

    logger := logging.LoggerFromRuntime(runtimeInstance)
    if nil == logger {
        return nil
    }

    _ = runContained(func() {
        logger.Warning(
            "outbox message dead-lettered",
            loggingcontract.Context{
                "id":        pending.Id,
                "type":      pending.TypeName,
                "attempts":  attempts,
                "lastError": storedError,
            },
        )
    })

    return nil
}

/* maximumStoredErrorLength bounds what goes into the row's last_error column. The narrowest schema the store's own EnsureSchema can produce maps the field to a VARCHAR whose default length is 255, and a resolution write refused for an over-long diagnostic would lose the resolution itself — the row would silently re-surface after the visibility timeout with nothing recorded. */
const maximumStoredErrorLength = 250

func isTypedNil(err error) bool {
    reflected := reflect.ValueOf(err)
    switch reflected.Kind() {
    case reflect.Pointer, reflect.Map, reflect.Slice, reflect.Chan, reflect.Func:
        return reflected.IsNil()
    default:
        return false
    }
}

/* errorText reads an error of the application's under a recover: asked for no depth, the chain is the error's own text, and none for a typed nil */
func errorText(err error) string {
    return strings.Join(exception.BuildCauseChain(err, 0), "")
}

/* storedLastError renders a delivery failure for the row's last_error column with its cause chain, since a melody error's string is its message alone and the broker's verdict would be lost. */
func storedLastError(prefix string, err error) string {
    parts := append([]string{prefix + errorText(err)}, exception.BuildCauseChain(errors.Unwrap(err), 8)...)

    rendered := strings.Join(parts, " <- ")
    if maximumStoredErrorLength < len(rendered) {
        /* the cut backs off to a rune boundary: a byte-offset cut through a multi-byte rune leaves an invalid string, which a strict utf8mb4 column refuses — failing the very resolution write the cap exists to protect, so the row re-surfaced every visibility timeout with nothing recorded */
        cut := maximumStoredErrorLength
        for 0 < cut && false == utf8.RuneStart(rendered[cut]) {
            cut--
        }

        rendered = rendered[:cut]
    }

    return rendered
}

/* resolutionWriteOutcome reports a failed resolution write together with the delivery failure it was recording, so the operator learns why the publish failed as well as that the UPDATE did. */
func resolutionWriteOutcome(writeErr error, deliveryError string) error {
    if nil == writeErr {
        return nil
    }

    return exception.NewError(
        "outbox resolution write failed after a delivery failure - the row stays claimed and re-surfaces after the visibility timeout",
        map[string]any{"deliveryError": deliveryError},
        writeErr,
    )
}

func (instance *Relay) acquireLease(runtimeInstance runtimecontract.Runtime) (func(), func(runtimecontract.Runtime) error, bool, error) {
    noopRelease := func() {}
    noopRefresh := func(runtimecontract.Runtime) error { return nil }

    if nil == instance.config.Locker {
        return noopRelease, noopRefresh, true, nil
    }

    lock := instance.config.Locker.CreateLock(instance.config.LockName, instance.config.LockTtl)

    acquired, acquireErr := lock.Acquire(runtimeInstance)
    if nil != acquireErr {
        return noopRelease, noopRefresh, false, acquireErr
    }

    if false == acquired {
        return noopRelease, noopRefresh, false, nil
    }

    return func() {
            instance.releaseLease(runtimeInstance, lock)
        }, func(refreshRuntime runtimecontract.Runtime) error {
            return lock.Refresh(refreshRuntime, instance.config.LockTtl)
        }, true, nil
}

/* releaseLease drops the lease on a context detached from the run and bounded by lockReleaseTimeout, then reports a failure: a lease left behind is invisible otherwise, and it holds back every other replica until it expires. */
func (instance *Relay) releaseLease(runtimeInstance runtimecontract.Runtime, lock lockcontract.Lock) {
    releaseContext, cancelRelease := context.WithTimeout(
        context.WithoutCancel(runtimeInstance.Context()),
        lockReleaseTimeout,
    )
    defer cancelRelease()

    releaseRuntime := runtime.New(releaseContext, runtimeInstance.Scope(), runtimeInstance.Container())

    releaseErr := lock.Release(releaseRuntime)
    if nil == releaseErr {
        return
    }

    logger := logging.LoggerFromRuntime(runtimeInstance)
    if nil == logger {
        return
    }

    logger.Error(
        "outbox relay lease release failed",
        exception.LogContext(
            releaseErr,
            exceptioncontract.Context{
                "lock": instance.config.LockName,
            },
        ),
    )
}

/* outboxMessageId is the stable, deterministic message id derived from the outbox row id. The prefix namespaces it so it does not collide with ids other producers assign on the same transport. */
func outboxMessageId(id int64) string {
    return "melody-outbox-" + strconv.FormatInt(id, 10)
}

/* nextBackoff is the delay before the next attempt: InitialBackoff grown by BackoffFactor for each prior attempt, capped at MaxBackoff. */
func (instance *Relay) nextBackoff(attempts int) time.Duration {
    delay := instance.config.InitialBackoff
    maxBackoff := instance.config.MaxBackoff

    for step := 1; step < attempts; step++ {
        /* grow in float space and clamp before converting: a very large MaxBackoff and a high factor can push the product past the int64 range, where time.Duration(float64) wraps to a negative duration and defeats the `>= MaxBackoff` clamp, causing an immediate-retry storm. */
        next := float64(delay) * instance.config.BackoffFactor
        if next >= float64(maxBackoff) {
            return maxBackoff
        }

        delay = time.Duration(next)
        if 0 > delay {
            return maxBackoff
        }
    }

    if delay > maxBackoff || 0 > delay {
        return maxBackoff
    }

    return delay
}

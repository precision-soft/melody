package outbox

import (
    "context"
    "encoding/json"
    "errors"
    "fmt"
    "math"
    "runtime/debug"
    "slices"
    "strconv"
    "strings"
    "sync/atomic"
    "time"
    "unicode/utf8"

    "github.com/precision-soft/melody/v4/bound"
    melodyconfig "github.com/precision-soft/melody/v4/config"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    melodylock "github.com/precision-soft/melody/v4/lock"
    lockcontract "github.com/precision-soft/melody/v4/lock/contract"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    "github.com/precision-soft/melody/v4/messagebus"
    messagebuscontract "github.com/precision-soft/melody/v4/messagebus/contract"
)

/* RelayConfig: the relay is at-least-once and needs SELECT … FOR UPDATE SKIP LOCKED (PostgreSQL, MySQL 8+); a Locker only keeps other instances idle. */
type RelayConfig struct {
    Locker lockcontract.Locker

    /* TransportName drains the rows enqueued with EnqueueOptions.Transport equal to it; one relay per name. */
    TransportName string

    /* LockName is used verbatim; empty, <namespace>:outbox:relay[:<TransportName>] from the runtime's configuration. */
    LockName string

    /* LockTtl is the lease the lock is held and refreshed under: 30s when left out, at least 1s, unlimited refused. */
    LockTtl bound.Duration

    /* VisibilityTimeout hides a claimed row from other claimers and must exceed one batch's drain: 5m when left out, at least 1s, unlimited refused. */
    VisibilityTimeout bound.Duration

    /* BatchSize is the rows claimed per RunOnce: 100 when left out, at least 1 and at most 100000, since it sizes a slice pre-allocation, unlimited refused. */
    BatchSize bound.Count

    /* MaxAttempts is the send failures after which a row is dead-lettered: 12 when left out, at least 1, unlimited refused. */
    MaxAttempts bound.Count

    /* MaxDeliveryAttempts dead-letters a row that crashes or hangs the relay before resolve, every recorded attempt counting: twice MaxAttempts when left out, saturating, at or below MaxAttempts refused, unlimited refused. */
    MaxDeliveryAttempts bound.Count

    /* Backoff is the retry delay after a send failure: 15s first, doubled after every attempt, capped at 10m, each field taking that default when left out. */
    Backoff bound.Backoff

    /* ResolutionTimeout bounds one resolution write — sent, rescheduled or dead — on its own detached context: 5s when left out, at least 1ms, unlimited refused. */
    ResolutionTimeout bound.Duration

    /* LockerFailureOpen drains without the lease when the Locker cannot answer, journalled once per outage; it requires a Locker. */
    LockerFailureOpen bool

    /* UnavailableBackoff delays a row whose send met an unreachable transport, uncharged: 15s first, doubled per outage pass, capped at 1m. */
    UnavailableBackoff bound.Backoff
}

/* NewRelay never closes transport; a nil repository, transport or codec panics naming the argument, a limit outside its rule naming the field. */
func NewRelay(repository Repository, transport messagebuscontract.Transport, codec MessageCodec, config RelayConfig) *Relay {
    if nil == repository {
        exception.Panic(exception.NewError("outbox relay repository is nil", exceptioncontract.Context{"argument": "repository"}, nil))
    }

    if nil == transport {
        exception.Panic(exception.NewError("outbox relay transport is nil", exceptioncontract.Context{"argument": "transport"}, nil))
    }

    if nil == codec {
        exception.Panic(exception.NewError("outbox relay codec is nil", exceptioncontract.Context{"argument": "codec"}, nil))
    }

    resolved, resolveErr := resolveRelayConfig(config)
    if nil != resolveErr {
        exception.Panic(exception.FromError(resolveErr))
    }

    resolved.Repository = repository
    resolved.Transport = transport
    resolved.Codec = codec

    return &Relay{config: resolved}
}

type Relay struct {
    config       resolvedRelay
    outagePasses atomic.Int64
    /* set once the outage's ERROR is written, so a failed first write leaves it to the next */
    outageReported atomic.Bool
    lockerOutage   atomic.Bool
}

/* RunOnce answers the published count, 0 when another instance holds the lease. */
func (instance *Relay) RunOnce(runtimeInstance containercontract.Runtime) (int, error) {
    if refuseErr := containercontract.RefuseNilRuntime(runtimeInstance, "outbox.Relay.RunOnce"); nil != refuseErr {
        return 0, refuseErr
    }

    release, refresh, acquired, lockErr := instance.acquireLease(runtimeInstance)
    if nil != lockErr {
        return 0, lockErr
    }

    if false == acquired {
        return 0, nil
    }

    defer release()

    /* refreshed twice per ttl, anchored at acquisition: a blocked claim consumes the lease */
    refreshInterval := instance.config.LockTtl / 2
    lastRefresh := time.Now()

    due, dueErr := instance.config.Repository.ClaimDueMessages(runtimeInstance, ClaimOptions{Transport: instance.config.TransportName, Limit: bound.Of(instance.config.BatchSize), Visibility: bound.Of(instance.config.VisibilityTimeout)})
    if nil != dueErr {
        return 0, dueErr
    }

    published := 0

    var refreshErr error
    keepLease := func() {
        if nil == refreshErr && 0 < refreshInterval && time.Since(lastRefresh) >= refreshInterval {
            if failure := refresh(runtimeInstance); nil != failure {
                /* fenced by the claim token, so draining beside a new lease holder publishes nothing twice */
                refreshErr = failure
            } else {
                lastRefresh = time.Now()
            }
        }
    }

    endBatch := func(stoppedIndex int, batchErr error) error {
        if stoppedIndex+1 < len(due) {
            instance.releaseClaims(runtimeInstance, due[stoppedIndex+1:])
        }

        return instance.batchFailureOutcome(runtimeInstance, batchErr, refreshErr)
    }

    for index := 0; index < len(due); index++ {
        /* the first claimed row is still handled under a cancelled run, so its lease and its attempt are settled; the check stops the batch between rows */
        if cancelErr := runtimeInstance.Context().Err(); 0 < index && nil != cancelErr {
            return published, endBatch(index-1, exception.NewError(
                "outbox relay batch stopped by the run's cancellation - the rows not reached are released",
                nil,
                cancelErr,
            ))
        }

        pending := due[index]
        keepLease()

        /* counted before the error: a message whose MarkSent failed was still published */
        delivered, failure, deliverErr := instance.deliver(runtimeInstance, pending)
        if true == delivered {
            published++
        }

        if nil != deliverErr {
            return published, endBatch(index, deliverErr)
        }

        if nil == failure {
            continue
        }

        if nil != failure.unavailable {
            resolved, probed, probeDelivered, resolveErr := instance.resolveUnavailable(runtimeInstance, *failure.unavailable, due[index+1:], keepLease)
            if true == probeDelivered {
                published++
            }

            if nil != resolveErr {
                /* the probed row was written for too, so the batch stopped past it */
                return published, endBatch(index+probed, resolveErr)
            }

            /* answered by the transport or not, the failed row holds the rows past the probe, the probe the one row sent ahead of it */
            failure = resolved
            index = index + probed

            /* a resolution whose claim was lost to another relay is no failure of this run: that relay owns the row now */
            if nil == failure {
                continue
            }
        }

        if handled, holdErr := instance.holdUnreached(runtimeInstance, pending.Id, *failure, due[index+1:], keepLease); nil != holdErr {
            return published, endBatch(index+handled, holdErr)
        }

        break
    }

    if nil != refreshErr {
        return published, exception.NewError(
            "outbox relay lease refresh failed - the claimed batch was drained under its claim tokens, to its end or to a failed send",
            exceptioncontract.Context{"lock": instance.lockName(runtimeInstance)},
            refreshErr,
        )
    }

    return published, nil
}

/* detached from the run's cancellation; a failed release is logged, the visibility timeout re-surfacing the rows */
func (instance *Relay) releaseClaims(runtimeInstance containercontract.Runtime, unreached []Pending) {
    ids := make([]int64, 0, len(unreached))
    for _, pending := range unreached {
        ids = append(ids, pending.Id)
    }

    releaseErr := instance.resolve(runtimeInstance, func(resolutionRuntime containercontract.Runtime) error {
        _, releaseErr := instance.config.Repository.ReleaseClaims(resolutionRuntime, ids, unreached[0].ClaimToken, ReleaseClaimsOptions{})

        return releaseErr
    })
    if nil == releaseErr {
        return
    }

    logger := logging.LoggerFromRuntime(runtimeInstance)

    _ = runContained(func() {
        logger.Error(
            "outbox relay claim release failed - the claimed rows re-surface after the visibility timeout",
            exception.LogContext(releaseErr, exception.LogContextOptions{}),
        )
    })
}

/* the repository failure stays the cause, the refresh failure travelling in the context, so errors.Is still reaches a cancellation */
func (instance *Relay) batchFailureOutcome(runtimeInstance containercontract.Runtime, deliverErr error, refreshErr error) error {
    if nil == refreshErr {
        return deliverErr
    }

    return exception.NewError(
        "outbox relay batch failed after its lease refresh had already failed",
        exceptioncontract.Context{
            "lock":         instance.lockName(runtimeInstance),
            "refreshError": errorText(refreshErr),
        },
        deliverErr,
    )
}

/* a panic is answered as an error, so the row is charged instead of the relay dying on it at every claim */
func runContained(step func()) (recoveredErr error) {
    recoveredErr, _ = runContainedWithStack(step)

    return recoveredErr
}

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

/* the only trace of a contained panic in the process log; contained itself, since the logger can panic */
func (instance *Relay) reportContainedPanic(runtimeInstance containercontract.Runtime, id int64, phase string, panicErr error, panicStack string) {
    logger := logging.LoggerFromRuntime(runtimeInstance)

    _ = runContained(func() {
        logger.Error(
            "outbox delivery panicked",
            exception.LogContext(
                panicErr,
                exception.LogContextOptions{
                    Extra: exceptioncontract.Context{
                        "id":         id,
                        "phase":      phase,
                        "panicStack": panicStack,
                    },
                },
            ),
        )
    })
}

type failedSend struct {
    cause       error
    retryAt     time.Time
    unavailable *unavailableSend

    /* noVerdict marks an unmarked failure the transport did not answer about the message: a contained panic, or a transport whose close began */
    noVerdict bool
}

type unavailableSend struct {
    pending     Pending
    sendErr     error
    storedError string
}

/* charges the unreached rows nothing and answers how many it wrote for, so the batch's end hands back only the rows after them */
func (instance *Relay) holdUnreached(runtimeInstance containercontract.Runtime, failedId int64, failure failedSend, unreached []Pending, keepLease func()) (int, error) {
    if 0 == len(unreached) {
        return 0, nil
    }

    heldError := storedLastError("held behind outbox row "+strconv.FormatInt(failedId, 10)+", whose send failed: ", failure.cause)

    for heldIndex, held := range unreached {
        /* a cancelled run stops: each write runs detached, so a signal would wait one write per remaining row */
        if cancelErr := runtimeInstance.Context().Err(); nil != cancelErr {
            return heldIndex, exception.NewError(
                "outbox relay hold interrupted by the run's cancellation - the rows not handed back are released",
                exceptioncontract.Context{"failedId": failedId},
                cancelErr,
            )
        }

        keepLease()

        holdErr := withoutLostClaim(instance.resolveNaming(runtimeInstance, heldError, func(resolutionRuntime containercontract.Runtime, lastError string) error {
            return instance.config.Repository.Reschedule(resolutionRuntime, held.Id, held.ClaimToken, RescheduleOptions{Attempts: held.Attempts, AvailableAt: failure.retryAt, LastError: lastError})
        }))
        if nil != holdErr {
            return heldIndex + 1, exception.NewError(
                "outbox relay hold write failed after a failed send - the held row re-surfaces after the visibility timeout, the rows after it are released",
                exceptioncontract.Context{"failedId": failedId, "heldId": held.Id},
                holdErr,
            )
        }
    }

    return len(unreached), nil
}

/* without this record a broker outage leaves no trace in the process log */
func (instance *Relay) reportFailedSend(runtimeInstance containercontract.Runtime, pending Pending, attempts int, sendErr error, logContext exceptioncontract.Context) {
    logger := logging.LoggerFromRuntime(runtimeInstance)

    logContext["id"] = pending.Id
    logContext["type"] = pending.TypeName
    logContext["attempts"] = attempts
    logContext["maxAttempts"] = instance.config.MaxAttempts

    _ = runContained(func() {
        logger.Error("outbox message send failed", exception.LogContext(sendErr, exception.LogContextOptions{Extra: logContext}))
    })
}

/* decode and send run contained; the repository's calls do not, since a resolution after a repository panic would go to the same repository */
func (instance *Relay) deliver(runtimeInstance containercontract.Runtime, pending Pending) (delivered bool, failure *failedSend, err error) {
    ctx := runtimeInstance.Context()

    /* a row that hangs the relay advances only its own poison counter, and a cancelled run still settles it */
    var recordResult RecordDeliveryAttemptResult
    recordErr := instance.resolve(runtimeInstance, func(resolutionRuntime containercontract.Runtime) error {
        var writeErr error
        recordResult, writeErr = instance.config.Repository.RecordDeliveryAttempt(resolutionRuntime, pending.Id, pending.ClaimToken, RecordDeliveryAttemptOptions{})

        return writeErr
    })
    if nil != recordErr {
        return false, nil, recordErr
    }

    if false == recordResult.Claimed {
        /* the claim lapsed and another instance owns the row */
        return false, nil, nil
    }

    if recordResult.DeliveryAttempts > instance.config.MaxDeliveryAttempts {
        /* past the delivery cap the row keeps crashing or hanging the relay before resolve, so it is dead-lettered as poison */
        return false, nil, withoutLostClaim(instance.markDead(runtimeInstance, pending, pending.Attempts, "exceeded max delivery attempts (poison crashing the relay between claim and resolve)"))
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

    if false == exception.IsNil(decodeErr) {
        /* an undecodable row can never succeed, so it is dead-lettered at once */
        storedError := storedLastError("decode: ", decodeErr)

        return false, nil, resolutionWriteOutcome(
            instance.markDead(runtimeInstance, pending, pending.Attempts, storedError),
            storedError,
        )
    }

    /* delivery is at-least-once, so a message always publishes under its row id for consumers to deduplicate */
    stamps := []messagebuscontract.Stamp{messagebus.MessageIdStamp{MessageId: outboxMessageId(pending.Table, pending.Id)}}

    if "" != pending.Headers {
        headers := map[string]string{}
        if headersErr := json.Unmarshal([]byte(pending.Headers), &headers); nil != headersErr {
            /* stored headers that do not decode are poison as an undecodable payload is */
            storedError := storedLastError("headers: ", headersErr)

            return false, nil, resolutionWriteOutcome(
                instance.markDead(runtimeInstance, pending, pending.Attempts, storedError),
                storedError,
            )
        }

        stamps = append(stamps, messagebus.HeadersStamp{Headers: headers})
    }

    envelope := messagebus.NewEnvelope(message, stamps)

    var sendErr error
    sendPanic, sendPanicStack := runContainedWithStack(func() {
        sendErr = instance.config.Transport.Send(runtimeInstance, envelope)
        /* a typed nil is a message sent */
        if true == exception.IsNil(sendErr) {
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
        instance.endOutage(runtimeInstance)

        return true, nil, withoutLostClaim(instance.resolve(runtimeInstance, func(resolutionRuntime containercontract.Runtime) error {
            return instance.config.Repository.MarkSent(resolutionRuntime, pending.Id, pending.ClaimToken, MarkSentOptions{})
        }))
    }

    storedError := storedLastError(storedErrorPrefix, sendErr)

    if nil == sendPanic && nil != ctx.Err() {
        return false, nil, instance.handBackCut(runtimeInstance, pending, storedError, sendErr)
    }

    /* a transport whose close began answered nothing about the message: handed back uncharged, as an outage is */
    if nil == sendPanic && (true == exception.IsInfrastructureFailure(sendErr) || true == exception.ChainIs(sendErr, messagebus.ErrTransportClosing)) {
        return false, &failedSend{cause: sendErr, unavailable: &unavailableSend{pending: pending, sendErr: sendErr, storedError: storedError}}, nil
    }

    return instance.chargeFailedSend(runtimeInstance, pending, sendErr, storedError, nil != sendPanic)
}

/* a failure the transport answered about the message proves it reachable, so it ends an outage; a contained panic is charged to its row but proves nothing about the transport */
func (instance *Relay) chargeFailedSend(runtimeInstance containercontract.Runtime, pending Pending, sendErr error, storedError string, panicked bool) (bool, *failedSend, error) {
    sendPanic := panicked

    if false == sendPanic && false == exception.IsInfrastructureFailure(sendErr) {
        instance.endOutage(runtimeInstance)
    }

    attempts := pending.Attempts + 1
    if attempts >= instance.config.MaxAttempts {
        markErr := instance.markDead(runtimeInstance, pending, attempts, storedError)
        if true == exception.ChainIs(markErr, ErrClaimLost) {
            return false, nil, nil
        }

        deadErr := resolutionWriteOutcome(markErr, storedError)

        /* the record follows the resolution: a row whose write failed never reached the state it would name */
        if nil == deadErr && false == sendPanic {
            instance.reportFailedSend(runtimeInstance, pending, attempts, sendErr, exceptioncontract.Context{"deadLettered": true})
        }

        return false, &failedSend{cause: sendErr, retryAt: time.Now().Add(instance.nextBackoff(attempts)), noVerdict: sendPanic}, deadErr
    }

    availableAt := time.Now().Add(instance.nextBackoff(attempts))

    writeErr := instance.resolveNaming(runtimeInstance, storedError, func(resolutionRuntime containercontract.Runtime, lastError string) error {
        return instance.config.Repository.Reschedule(resolutionRuntime, pending.Id, pending.ClaimToken, RescheduleOptions{Attempts: attempts, AvailableAt: availableAt, LastError: lastError})
    })
    if true == exception.ChainIs(writeErr, ErrClaimLost) {
        return false, nil, nil
    }

    rescheduleErr := resolutionWriteOutcome(writeErr, storedError)

    if nil == rescheduleErr && false == sendPanic {
        instance.reportFailedSend(runtimeInstance, pending, attempts, sendErr, exceptioncontract.Context{"availableAt": availableAt})
    }

    return false, &failedSend{cause: sendErr, retryAt: availableAt, noVerdict: sendPanic}, rescheduleErr
}

/* a cut send says nothing about the message: back due at once, uncharged, the delivery attempt kept so a send hanging every run still reaches MaxDeliveryAttempts */
func (instance *Relay) handBackCut(runtimeInstance containercontract.Runtime, pending Pending, storedError string, sendErr error) error {
    ctx := runtimeInstance.Context()

    writeErr := resolutionWriteOutcome(
        instance.resolveNaming(runtimeInstance, storedError, func(resolutionRuntime containercontract.Runtime, lastError string) error {
            return instance.config.Repository.Reschedule(resolutionRuntime, pending.Id, pending.ClaimToken, RescheduleOptions{Attempts: pending.Attempts, AvailableAt: time.Now(), LastError: lastError})
        }),
        storedError,
    )

    return errors.Join(
        exception.NewError("outbox relay send cut by the run's cancellation - the row is due again, uncharged", exceptioncontract.Context{"id": pending.Id, "sendError": errorText(sendErr)}, ctx.Err()),
        writeErr,
    )
}

func (instance *Relay) handBackUncharged(runtimeInstance containercontract.Runtime, unavailable unavailableSend, availableAt time.Time, mayReport bool) error {
    writeErr := instance.resolveNaming(runtimeInstance, unavailable.storedError, func(resolutionRuntime containercontract.Runtime, lastError string) error {
        return instance.config.Repository.Reschedule(resolutionRuntime, unavailable.pending.Id, unavailable.pending.ClaimToken, RescheduleOptions{AvailableAt: availableAt, LastError: lastError, Uncharged: true})
    })
    if true == exception.ChainIs(writeErr, ErrClaimLost) {
        return nil
    }

    handBackErr := resolutionWriteOutcome(writeErr, unavailable.storedError)

    if nil == handBackErr && true == mayReport && true == instance.outageReported.CompareAndSwap(false, true) {
        instance.reportFailedSend(runtimeInstance, unavailable.pending, unavailable.pending.Attempts, unavailable.sendErr, exceptioncontract.Context{"availableAt": availableAt, "transportUnavailable": true})
    }

    return handBackErr
}

/* the next row probes the transport: delivered, or failed on a verdict the transport answered, the failure was the message's and is charged; otherwise an outage, charged nothing; either way the answered failure holds the rows after the probe */
func (instance *Relay) resolveUnavailable(runtimeInstance containercontract.Runtime, unavailable unavailableSend, rest []Pending, keepLease func()) (failure *failedSend, probed int, probeDelivered bool, err error) {
    var probeFailure *failedSend

    if 0 < len(rest) {
        keepLease()

        delivered, probeResult, probeErr := instance.deliver(runtimeInstance, rest[0])
        if true == delivered {
            _, charged, chargeErr := instance.chargeFailedSend(runtimeInstance, unavailable.pending, unavailable.sendErr, unavailable.storedError, false)

            return charged, 1, true, errors.Join(probeErr, chargeErr)
        }

        /* a probe refused on a verdict means the transport answers, its own write failing or not: the first failure is its message's too */
        if nil != probeResult && nil == probeResult.unavailable && false == probeResult.noVerdict {
            _, charged, chargeErr := instance.chargeFailedSend(runtimeInstance, unavailable.pending, unavailable.sendErr, unavailable.storedError, false)
            if nil == charged {
                /* the first row went to another relay, and the probe's own refusal still holds the rows behind it */
                charged = probeResult
            }

            return charged, 1, false, errors.Join(probeErr, chargeErr)
        }

        if nil != probeErr {
            if nil != runtimeInstance.Context().Err() {
                /* the probe was cut by the run's cancellation, no evidence about the transport: the first row goes back as the probe did */
                return nil, 1, false, errors.Join(probeErr, instance.handBackCut(runtimeInstance, unavailable.pending, unavailable.storedError, unavailable.sendErr))
            }

            return nil, 1, false, errors.Join(probeErr, instance.handBackOutage(runtimeInstance, unavailable))
        }

        probed = 1
        probeFailure = probeResult
    }

    var probeUnavailable *unavailableSend
    if nil != probeFailure {
        probeUnavailable = probeFailure.unavailable
    }

    passes := instance.outagePasses.Add(1)
    availableAt := time.Now().Add(instance.outageBackoff(passes))

    /* the probe is handed back even when the first row's write failed, since the batch ends past the probe and releases only the rows after it */
    handBackErr := instance.handBackUncharged(runtimeInstance, unavailable, availableAt, true)
    if nil != probeUnavailable {
        handBackErr = errors.Join(handBackErr, instance.handBackUncharged(runtimeInstance, *probeUnavailable, availableAt, false))
    }

    return &failedSend{cause: unavailable.sendErr, retryAt: availableAt}, probed, false, handBackErr
}

func (instance *Relay) handBackOutage(runtimeInstance containercontract.Runtime, unavailable unavailableSend) error {
    passes := instance.outagePasses.Add(1)

    return instance.handBackUncharged(runtimeInstance, unavailable, time.Now().Add(instance.outageBackoff(passes)), true)
}

func (instance *Relay) outageBackoff(passes int64) time.Duration {
    return instance.config.UnavailableBackoff.Delay(int(min(passes, int64(math.MaxInt32))))
}

func (instance *Relay) endOutage(runtimeInstance containercontract.Runtime) {
    passes := instance.outagePasses.Swap(0)
    instance.outageReported.Store(false)

    if 0 == passes {
        return
    }

    logger := logging.LoggerFromRuntime(runtimeInstance)

    _ = runContained(func() {
        logger.Info("outbox relay transport answers again", nil)
    })
}

/* detached from the run's cancellation, so a SIGTERM between a send and its mark cannot republish the row */
func (instance *Relay) resolve(runtimeInstance containercontract.Runtime, write func(resolutionRuntime containercontract.Runtime) error) error {
    resolutionContext, cancel := context.WithTimeout(context.WithoutCancel(runtimeInstance.Context()), instance.config.ResolutionTimeout)
    defer cancel()

    return write(runtime.WithContext(runtimeInstance, resolutionContext))
}

/* refusesTheText answers whether the server refused a character: mysql error 1366, or postgres 22P05 for one its encoding lacks */
func refusesTheText(writeErr error) bool {
    return nil != writeErr && slices.ContainsFunc(exception.BuildCauseChain(writeErr, 8), func(link string) bool {
        return true == strings.Contains(link, "Error 1366") || true == strings.Contains(link, "22P05")
    })
}

/* resolveNaming is resolve for a write that carries an error text: a last_error column of a narrow character set refuses the text and the row's resolution with it, so a refused write is made once more in ascii */
func (instance *Relay) resolveNaming(runtimeInstance containercontract.Runtime, lastError string, write func(resolutionRuntime containercontract.Runtime, lastError string) error) error {
    writeErr := instance.resolve(runtimeInstance, func(resolutionRuntime containercontract.Runtime) error {
        return write(resolutionRuntime, lastError)
    })

    asciiError := strings.Map(
        func(character rune) rune {
            if utf8.RuneSelf <= character {
                return '?'
            }

            return character
        },
        lastError,
    )

    if false == refusesTheText(writeErr) || asciiError == lastError {
        return writeErr
    }

    return instance.resolve(runtimeInstance, func(resolutionRuntime containercontract.Runtime) error {
        return write(resolutionRuntime, asciiError)
    })
}

/* the WARNING is a dead row's only trace beside last_error */
func (instance *Relay) markDead(runtimeInstance containercontract.Runtime, pending Pending, attempts int, storedError string) error {
    markErr := instance.resolveNaming(runtimeInstance, storedError, func(resolutionRuntime containercontract.Runtime, lastError string) error {
        return instance.config.Repository.MarkDead(resolutionRuntime, pending.Id, pending.ClaimToken, MarkDeadOptions{Attempts: attempts, LastError: lastError})
    })
    /* a lost claim is answered as it is, so no caller names a dead-lettering it did not make */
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

/* EnsureSchema's narrowest mapping is a VARCHAR(255), and an over-long last_error would fail the resolution write */
const maximumStoredErrorLength = 250

/* errorText reads an error of the application's under a recover: asked for no depth, the chain is the error's own text, and none for a typed nil */
func errorText(err error) string {
    return strings.Join(exception.BuildCauseChain(err, 0), "")
}

/* with its cause chain, since a melody error's string is its message alone */
func storedLastError(prefix string, err error) string {
    parts := append([]string{prefix + errorText(err)}, exception.BuildCauseChain(errors.Unwrap(err), 8)...)

    /* a postgres text column refuses a NUL and a strict utf8mb4 one an invalid byte, either of which would fail the resolution write */
    rendered := strings.ReplaceAll(strings.ToValidUTF8(strings.Join(parts, " <- "), "\uFFFD"), "\x00", "\uFFFD")
    if maximumStoredErrorLength < len(rendered) {
        /* cut on a rune boundary, since a strict utf8mb4 column refuses an invalid string and the resolution write would fail */
        cut := maximumStoredErrorLength
        for 0 < cut && false == utf8.RuneStart(rendered[cut]) {
            cut--
        }

        rendered = rendered[:cut]
    }

    return rendered
}

/* a write that lost its claim left the row to the instance holding it, which resolves it, so it is no failure of this run */
func withoutLostClaim(writeErr error) error {
    if true == exception.ChainIs(writeErr, ErrClaimLost) {
        return nil
    }

    return writeErr
}

func resolutionWriteOutcome(writeErr error, deliveryError string) error {
    writeErr = withoutLostClaim(writeErr)
    if nil == writeErr {
        return nil
    }

    return exception.NewError(
        "outbox resolution write failed after a delivery failure - the row stays claimed and re-surfaces after the visibility timeout",
        map[string]any{"deliveryError": deliveryError},
        writeErr,
    )
}

func (instance *Relay) lockName(runtimeInstance containercontract.Runtime) string {
    if "" != instance.config.LockName {
        return instance.config.LockName
    }

    suffix := defaultLockNameSuffix
    if "" != instance.config.TransportName {
        /* each transport's relay drains rows of its own, so it must not wait on another's lock */
        suffix += ":" + instance.config.TransportName
    }

    return melodyconfig.NamespaceFromRuntime(runtimeInstance) + suffix
}

/* only an outage the locker marked through exception.MarkInfrastructureFailure opens the drain; the run's own cancellation and a refusal end the run */
func (instance *Relay) lockerFailed(runtimeInstance containercontract.Runtime, lockerErr error) (bool, error) {
    if false == instance.config.LockerFailureOpen || nil != runtimeInstance.Context().Err() || false == exception.IsInfrastructureFailure(lockerErr) {
        return false, lockerErr
    }

    if false == instance.lockerOutage.CompareAndSwap(false, true) {
        return true, nil
    }

    logger := logging.LoggerFromRuntime(runtimeInstance)
    if nil == logger {
        return true, nil
    }

    _ = runContained(func() {
        logger.Warning(
            "outbox relay locker failed, draining without the lease",
            exception.LogContext(
                lockerErr,
                exception.LogContextOptions{
                    Extra: exceptioncontract.Context{
                        "lock": instance.lockName(runtimeInstance),
                    },
                },
            ),
        )
    })

    return true, nil
}

func (instance *Relay) lockerAnswered(runtimeInstance containercontract.Runtime) {
    if false == instance.lockerOutage.CompareAndSwap(true, false) {
        return
    }

    logger := logging.LoggerFromRuntime(runtimeInstance)

    _ = runContained(func() {
        logger.Info("outbox relay locker answers again", loggingcontract.Context{"lock": instance.lockName(runtimeInstance)})
    })
}

func (instance *Relay) acquireLease(runtimeInstance containercontract.Runtime) (func(), func(containercontract.Runtime) error, bool, error) {
    noopRelease := func() {}
    noopRefresh := func(containercontract.Runtime) error { return nil }

    if nil == instance.config.Locker {
        return noopRelease, noopRefresh, true, nil
    }

    lock, createErr := melodylock.CreateLock(instance.config.Locker, instance.lockName(runtimeInstance), lockcontract.CreateLockOptions{Ttl: bound.Of(instance.config.LockTtl)})
    if nil != createErr {
        drainsOpen, lockerErr := instance.lockerFailed(runtimeInstance, createErr)

        return noopRelease, noopRefresh, drainsOpen, lockerErr
    }

    acquired, acquireErr := lock.Acquire(runtimeInstance)
    if nil != acquireErr {
        drainsOpen, lockerErr := instance.lockerFailed(runtimeInstance, acquireErr)

        return noopRelease, noopRefresh, drainsOpen, lockerErr
    }

    instance.lockerAnswered(runtimeInstance)

    if false == acquired {
        return noopRelease, noopRefresh, false, nil
    }

    return func() {
            instance.releaseLease(runtimeInstance, lock)
        }, func(refreshRuntime containercontract.Runtime) error {
            return lock.Refresh(refreshRuntime, lockcontract.RefreshOptions{Ttl: bound.Of(instance.config.LockTtl)})
        }, true, nil
}

/* detached, with no deadline of its own since the locker bounds its release; a lease left behind holds back every other replica */
func (instance *Relay) releaseLease(runtimeInstance containercontract.Runtime, lock lockcontract.Lock) {
    releaseRuntime := runtime.WithContext(runtimeInstance, context.WithoutCancel(runtimeInstance.Context()))

    releaseErr := lock.Release(releaseRuntime)
    if nil == releaseErr {
        return
    }

    logger := logging.LoggerFromRuntime(runtimeInstance)

    _ = runContained(func() {
        logger.Error(
            "outbox relay lease release failed",
            exception.LogContext(
                releaseErr,
                exception.LogContextOptions{
                    Extra: exceptioncontract.Context{
                        "lock": instance.lockName(runtimeInstance),
                    },
                },
            ),
        )
    })
}

/* a non-default table joins the id, since two tables number their rows alike */
func outboxMessageId(table string, id int64) string {
    if "" == table || DefaultTableName == table {
        return outboxMessageIdPrefix + strconv.FormatInt(id, 10)
    }

    return outboxMessageIdPrefix + table + "-" + strconv.FormatInt(id, 10)
}

func (instance *Relay) nextBackoff(attempts int) time.Duration {
    return instance.config.Backoff.Delay(attempts)
}

package event

import (
    "errors"
    "net"
    nethttp "net/http"
    "time"

    examplejournal "github.com/precision-soft/melody/v4/.example/journal"
    "github.com/precision-soft/melody/v4/.example/presenter"
    examplesecurity "github.com/precision-soft/melody/v4/.example/security"
    "github.com/precision-soft/melody/v4/.example/subscriber"
    melodybound "github.com/precision-soft/melody/v4/bound"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyexception "github.com/precision-soft/melody/v4/exception"
    melodyexceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
    melodylogging "github.com/precision-soft/melody/v4/logging"
)

/* StreamHandler resolves the hub per request rather than taking it at registration, so the provider that installs the hub's logger runs and the container knows it has a hub to close. The slots are the per-account count of open streams, taken at registration, and the hub's cap is the process's; the revision is how an open stream re-reads its account. */
func StreamHandler(slots *StreamSlots, revision StreamRevisionConfig) melodyhttpcontract.Handler {
    revision.mustBeComplete("handlerevent.StreamHandler")

    return func(runtimeInstance melodycontainercontract.Runtime, writer nethttp.ResponseWriter, request melodyhttpcontract.Request) (melodyhttpcontract.Response, error) {
        topic := TopicOf(request)

        /* the client names the topic, so opening a stream is not permission to read the topic asked for. The gate stands ahead of the writer because NewServerSentEventWriter commits the response (headers, 200, flush), and the kernel discards what a handler returns after that. */
        if false == topicIsReadableBy(runtimeInstance, topic) {
            return presenter.ApiError(runtimeInstance, request, nethttp.StatusForbidden, "not allowed to subscribe to this topic"), nil
        }

        hub, hubErr := subscriber.CatalogNotificationHubFromRuntime(runtimeInstance)
        if nil != hubErr {
            return presenter.ApiErrorWithErr(runtimeInstance, request, nethttp.StatusInternalServerError, "the event stream is unavailable", hubErr), nil
        }

        /* a hub that shut down still takes a subscription and ends it at once, so a stream that cannot be served is refused before the writer commits a 200 the client would reconnect into */
        if true == hub.IsClosed() {
            return presenter.ApiError(runtimeInstance, request, nethttp.StatusServiceUnavailable, "the event stream is shutting down"), nil
        }

        /* the count stands ahead of the writer for the same reason as the gates above: past the account's cap the client reads a 429 it can back off on, not a committed 200 that ends at once */
        release, slotTaken := acquireStreamSlot(runtimeInstance, slots)
        if false == slotTaken {
            return presenter.ApiError(runtimeInstance, request, nethttp.StatusTooManyRequests, "too many open event streams"), nil
        }
        defer release()

        /* the authority is opened while the response is still writable, so a request without a signed-in session reads a 401 */
        var authority *StreamAuthority
        if false == revision.Disabled {
            openedAuthority, refusal := OpenStreamAuthority(runtimeInstance, request, revision)
            if nil != refusal {
                return refusal, nil
            }

            authority = openedAuthority
        }

        /* the server cannot see the client of a HEAD leave, so a stream opened by one would keep its slot */
        if nethttp.MethodHead == request.HttpRequest().Method {
            return melodyhttp.EmptyResponse(nethttp.StatusNoContent), nil
        }

        subscriber, subscribeErr := hub.Subscribe(topic, melodyhttp.SubscribeOptions{})
        if true == errors.Is(subscribeErr, melodyhttp.ErrServerSentEventHubFull) {
            return presenter.ApiError(runtimeInstance, request, nethttp.StatusTooManyRequests, "too many open event streams"), nil
        }
        if nil != subscribeErr {
            return presenter.ApiErrorWithErr(runtimeInstance, request, nethttp.StatusInternalServerError, "the event stream is unavailable", subscribeErr), nil
        }
        defer hub.Unsubscribe(subscriber)

        /* the server arms its write deadline once, from the request line, so the writer re-arms it per frame with the server's own write timeout as the budget, and with the framework's when the server declares none. It bounds a write: a client that stops reading is cut one budget after the socket stops buffering, and the application declares no bound on a stream's whole life. */
        writeBudget := serverWriteTimeoutOf(request)

        serverSentEventWriter, serverSentEventErr := melodyhttp.NewServerSentEventWriter(writer, writerConfigOf(writeBudget))
        if nil != serverSentEventErr {
            return presenter.ApiErrorWithErr(runtimeInstance, request, nethttp.StatusInternalServerError, "streaming is not supported", serverSentEventErr), nil
        }

        commentErr := serverSentEventWriter.Comment("connected")
        if nil != commentErr {
            return nil, nil
        }

        requestContext := request.HttpRequest().Context()

        /* the keepalive keeps an idle stream alive under the re-armed deadline and finds a client that left without closing, since only a write can fail on a dead connection */
        keepalive := time.NewTicker(keepaliveIntervalFor(writeBudget))
        defer keepalive.Stop()

        /* a ticker of its own, which no event resets, so a busy stream is re-read on the same interval as an idle one; a disabled re-read leaves the channel nil, which never fires */
        var revisionTicks <-chan time.Time
        if nil != authority {
            revisionTicker := time.NewTicker(revision.Interval)
            defer revisionTicker.Stop()

            revisionTicks = revisionTicker.C
        }

        for {
            select {
            case <-requestContext.Done():
                return nil, nil
            case <-keepalive.C:
                if pingErr := serverSentEventWriter.Ping(); nil != pingErr {
                    journalServerSideCut(runtimeInstance, topic, "keepalive", pingErr)

                    return nil, nil
                }
            case <-revisionTicks:
                reason := checkStreamAuthority(runtimeInstance, requestContext, authority, topic)
                if streamClientLeft == reason {
                    return nil, nil
                }

                if "" != reason {
                    _ = serverSentEventWriter.Comment("closed: " + reason)

                    return nil, nil
                }
            case event, open := <-subscriber.Events():
                if false == open {
                    return nil, nil
                }

                if sendErr := serverSentEventWriter.Send(event); nil != sendErr {
                    journalServerSideCut(runtimeInstance, topic, "event", sendErr)

                    return nil, nil
                }

                /* the tick is counted from the last frame, so a busy stream pays for no keepalive it does not need */
                keepalive.Reset(keepaliveIntervalFor(writeBudget))
            }
        }
    }
}

/* acquireStreamSlot takes a slot for the account the request authenticated; the stream route admits authenticated readers alone, so a request without an account takes no slot */
func acquireStreamSlot(runtimeInstance melodycontainercontract.Runtime, slots *StreamSlots) (func(), bool) {
    if nil == slots {
        return nil, false
    }

    token, exists := examplesecurity.TokenFromRuntime(runtimeInstance)
    if false == exists || false == token.IsAuthenticated() || "" == token.UserIdentifier() {
        return nil, false
    }

    return slots.Acquire(token.UserIdentifier())
}

/* defaultKeepaliveInterval is the keepalive of a stream whose server declared no write timeout, half the framework's 30s budget the writer then re-arms */
const defaultKeepaliveInterval = 15 * time.Second

/* keepaliveIntervalFor is half the write budget, so two keepalives fit inside every budget; without a budget it is the default */
func keepaliveIntervalFor(writeBudget time.Duration) time.Duration {
    if 0 >= writeBudget {
        return defaultKeepaliveInterval
    }

    /* a ticker refuses a zero interval, and the floor keeps a budget under two seconds from producing one */
    return max(writeBudget/2, time.Second)
}

/* a server with no write timeout leaves the budget out, so the writer takes the framework's bounded one rather than none */
func writerConfigOf(serverWriteTimeout time.Duration) melodyhttp.ServerSentEventWriterConfig {
    if 0 >= serverWriteTimeout {
        return melodyhttp.ServerSentEventWriterConfig{}
    }

    return melodyhttp.ServerSentEventWriterConfig{WriteBudget: melodybound.Of(serverWriteTimeout)}
}

/* serverWriteTimeoutOf reads the write timeout of the server the request arrived on, from the context net/http puts it on; a request without a server has none to re-arm. */
func serverWriteTimeoutOf(request melodyhttpcontract.Request) time.Duration {
    server, isServer := request.HttpRequest().Context().Value(nethttp.ServerContextKey).(*nethttp.Server)
    if false == isServer || nil == server {
        return 0
    }

    return server.WriteTimeout
}

/* journalServerSideCut tells a client that left, a broken pipe or a reset, from a server cut because the re-armed write deadline expired with a frame in flight, which is a lost frame worth a warning. The two are told apart on the error: net/http cancels the request context on any write error, while only a deadline reports a net.Error whose Timeout is true. */
func journalServerSideCut(runtimeInstance melodycontainercontract.Runtime, topic string, frame string, writeErr error) {
    var networkErr net.Error
    if false == errors.As(writeErr, &networkErr) || false == networkErr.Timeout() {
        return
    }

    /* the journal goes through the application's door with a fallback, since LoggerFromRuntime answers nil for a runtime without a logger */
    examplejournal.LoggerOr(runtimeInstance, melodylogging.EmergencyLogger()).Warning(
        "event stream cut by the server with a frame in flight",
        melodyexception.LogContext(writeErr, melodyexception.LogContextOptions{Extra: melodyexceptioncontract.Context{"topic": topic, "frame": frame}}),
    )
}

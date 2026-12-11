package config

import (
    "context"
    "net"
    "net/netip"
    "strings"
    "sync"
    "time"

    examplejournal "github.com/precision-soft/melody/v4/.example/journal"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
    melodyhttpmiddleware "github.com/precision-soft/melody/v4/http/middleware"
    melodylogging "github.com/precision-soft/melody/v4/logging"
    melodyloggingcontract "github.com/precision-soft/melody/v4/logging/contract"
)

/* exampleForwardedHeadersPolicy is the list the kernel believes a forwarded scheme and a trace context from (the balancer clears the client's trace headers, .dev/docker/load-balancer/vhost.conf), and the default client list of the login door's limiter, which the example overrides */
func exampleForwardedHeadersPolicy() melodyhttpcontract.ForwardedHeadersPolicy {
    return melodyhttpcontract.ForwardedHeadersPolicy{
        TrustForwardedHeaders: true,
        TrustedProxyList: []string{
            "127.0.0.0/8",
            "::1/128",
            "10.0.0.0/8",
            "172.16.0.0/12",
            "192.168.0.0/16",
        },
    }
}

/* trustedProxyRefreshInterval is how long a resolved list is believed before its names are looked up again */
const trustedProxyRefreshInterval = time.Minute

/* trustedProxyFailedLookupRetryInterval is how soon a list holding a name that resolved to nothing is looked up again */
const trustedProxyFailedLookupRetryInterval = 5 * time.Second

/* trustedProxyWarningLogger reports an entry of the list that names nothing when the resolving request carries no logger of its own */
var trustedProxyWarningLogger = melodylogging.EmergencyLogger

/* trustedProxyClientIpAttribute is the request attribute the first answer about a request is kept under. */
const trustedProxyClientIpAttribute = "example.trustedProxy.clientIp"

/* trustedProxyLookupTimeout bounds one resolution of a trusted proxy name */
const trustedProxyLookupTimeout = 2 * time.Second

/* trustedProxyLookup is the name resolution the list goes through; a variable so a test can hand it a table. */
var trustedProxyLookup = func(host string) ([]string, error) {
    ctx, cancel := context.WithTimeout(context.Background(), trustedProxyLookupTimeout)
    defer cancel()

    return net.DefaultResolver.LookupHost(ctx, host)
}

/* trustedProxyResolver answers which client a request came from */
type trustedProxyResolver struct {
    entryList []string

    mutex         sync.Mutex
    resolver      melodyhttpmiddleware.ClientIpResolver
    nextRefreshAt time.Time
    refreshing    bool
    /* lookupFailed says the list in hand left out a name that did not resolve, so its next resolution is the five-second retry, run off the request path */
    lookupFailed bool
    /* retries tracks the retries running off the request path, which Close waits for, so the warning of the last one reaches the journal before the container closes it */
    retries sync.WaitGroup
    /* closed stops new retries off the request path once the http server shuts down */
    closed bool
    now    func() time.Time
    firstResolved     chan struct{}
    firstResolvedOnce sync.Once
    /* the lookup timeout once per name of the list */
    firstResolutionWait time.Duration
}

/* Close starts no retry off the request path from here on and waits for the one running, bounded by the lookup's own timeout */
func (instance *trustedProxyResolver) Close() {
    instance.mutex.Lock()
    instance.closed = true
    instance.mutex.Unlock()

    instance.retries.Wait()
}

/* newTrustedProxyResolver reads the comma-separated list and refuses an entry that can be nothing (an address with a port, a bracketed address, a prefix without its length), because skipped on every request it would narrow the list in silence */
func newTrustedProxyResolver(rawList string, now func() time.Time) *trustedProxyResolver {
    var entryList []string

    for _, rawEntry := range strings.Split(rawList, ",") {
        entry := strings.TrimSpace(rawEntry)
        if "" == entry {
            continue
        }

        if false == isPrefixOrAddress(entry) && true == strings.ContainsAny(entry, "/:[] ") {
            exception.Panic(exception.NewError(
                "a trusted proxy entry is neither a prefix, nor an address, nor a host name",
                exceptioncontract.Context{"key": environmentKeyTrustedProxyList, "entry": entry},
                nil,
            ))
        }

        entryList = append(entryList, entry)
    }

    names := 0
    for _, entry := range entryList {
        if false == isPrefixOrAddress(entry) {
            names++
        }
    }

    return &trustedProxyResolver{
        entryList:           entryList,
        now:                 now,
        firstResolved:       make(chan struct{}),
        firstResolutionWait: time.Duration(max(1, names)) * trustedProxyLookupTimeout,
    }
}

func isPrefixOrAddress(entry string) bool {
    if _, prefixErr := netip.ParsePrefix(entry); nil == prefixErr {
        return true
    }

    _, addressErr := netip.ParseAddr(entry)

    return nil == addressErr
}

/* Resolve is the ClientIpResolver both budgets are handed */
func (instance *trustedProxyResolver) Resolve(request melodyhttpcontract.Request) string {
    attributes := request.Attributes()
    if nil != attributes {
        if kept, found := attributes.Get(trustedProxyClientIpAttribute); true == found {
            if clientIp, isText := kept.(string); true == isText {
                return clientIp
            }
        }
    }

    /* resolved by the one request that re-resolves the list, so not every request pays for it */
    clientIp := instance.current(
        request.RuntimeInstance(),
        func() melodyloggingcontract.Logger {
            return examplejournal.LoggerOr(request.RuntimeInstance(), trustedProxyWarningLogger())
        },
        func() melodyloggingcontract.Logger {
            return applicationLoggerOr(request.RuntimeInstance(), trustedProxyWarningLogger())
        },
    )(request)

    if nil != attributes {
        attributes.Set(trustedProxyClientIpAttribute, clientIp)
    }

    return clientIp
}

/* current hands back the resolver over the list last resolved, resolving it when there is none or when its interval has passed */
func (instance *trustedProxyResolver) current(runtimeInstance melodycontainercontract.Runtime, loggerOf func() melodyloggingcontract.Logger, retryLoggerOf func() melodyloggingcontract.Logger) melodyhttpmiddleware.ClientIpResolver {
    instance.mutex.Lock()

    resolver := instance.resolver
    stale := nil == resolver || false == instance.now().Before(instance.nextRefreshAt)
    resolveHere := stale && false == instance.refreshing
    if true == resolveHere {
        instance.refreshing = true
    }

    retryOffThePath := resolveHere && nil != resolver && true == instance.lookupFailed

    if true == retryOffThePath && true == instance.closed {
        instance.refreshing = false
        instance.mutex.Unlock()

        return resolver
    }

    if true == retryOffThePath {
        instance.retries.Add(1)
    }

    instance.mutex.Unlock()

    if true == retryOffThePath {
        logger := retryLoggerOf()

        go func() {
            defer instance.retries.Done()

            instance.refresh(logger)
        }()

        return resolver
    }

    if true == resolveHere {
        return instance.refresh(loggerOf())
    }

    if nil == resolver {
        return instance.awaitFirstResolution(runtimeInstance)
    }

    return resolver
}

/* a request answered before the first list would key every budget on the balancer's address */
func (instance *trustedProxyResolver) awaitFirstResolution(runtimeInstance melodycontainercontract.Runtime) melodyhttpmiddleware.ClientIpResolver {
    var done <-chan struct{}
    if nil != runtimeInstance && nil != runtimeInstance.Context() {
        done = runtimeInstance.Context().Done()
    }

    timer := time.NewTimer(instance.firstResolutionWait)
    defer timer.Stop()

    select {
    case <-instance.firstResolved:
    case <-timer.C:
        return forwardedClientIpResolver(nil)
    case <-done:
        return forwardedClientIpResolver(nil)
    }

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    if nil == instance.resolver {
        return forwardedClientIpResolver(nil)
    }

    return instance.resolver
}

/* a resolution that panics clears refreshing and releases the requests waiting for the first list */
func (instance *trustedProxyResolver) refresh(logger melodyloggingcontract.Logger) melodyhttpmiddleware.ClientIpResolver {
    defer func() {
        instance.mutex.Lock()
        instance.refreshing = false
        instance.mutex.Unlock()

        instance.firstResolvedOnce.Do(func() {
            close(instance.firstResolved)
        })
    }()

    trustedProxyList, lookupFailed := instance.resolvedList(logger)
    resolved := forwardedClientIpResolver(trustedProxyList)

    refreshInterval := trustedProxyRefreshInterval
    if true == lookupFailed {
        refreshInterval = trustedProxyFailedLookupRetryInterval
    }

    instance.mutex.Lock()
    instance.resolver = resolved
    instance.lookupFailed = lookupFailed
    instance.nextRefreshAt = instance.now().Add(refreshInterval)
    instance.mutex.Unlock()

    return resolved
}

/* resolvedList is the list as the middleware reads it */
func (instance *trustedProxyResolver) resolvedList(logger melodyloggingcontract.Logger) (trustedProxyList []string, lookupFailed bool) {

    for _, entry := range instance.entryList {
        if true == isPrefixOrAddress(entry) {
            trustedProxyList = append(trustedProxyList, entry)

            continue
        }

        addressList, lookupErr := trustedProxyLookup(entry)
        if nil != lookupErr || 0 == len(addressList) {
            /* the lookup's error travels only when there is one */
            reportContext := melodyloggingcontract.Context{"key": environmentKeyTrustedProxyList, "entry": entry}
            if nil != lookupErr {
                reportContext["error"] = lookupErr.Error()
            }

            logger.Warning("trusted proxy entry names no address; skipped, its header is not believed", reportContext)

            lookupFailed = true

            continue
        }

        trustedProxyList = append(trustedProxyList, addressList...)
    }

    return trustedProxyList, lookupFailed
}

/* applicationLoggerOr answers the application's logger, resolved from the container rather than the request's scope, for a record written after the request is answered */
func applicationLoggerOr(runtimeInstance melodycontainercontract.Runtime, fallback melodyloggingcontract.Logger) melodyloggingcontract.Logger {
    logger, resolveErr := melodyruntime.FromRuntime[melodyloggingcontract.Logger](runtimeInstance, melodylogging.ServiceLogger)
    if nil != resolveErr || nil == logger {
        return fallback
    }

    return logger
}

/* trustedProxyList is the list as it resolves right now, the door the tests read the resolution through. */
func (instance *Module) trustedProxyList() []string {
    trustedProxyList, _ := instance.trustedProxyResolver.resolvedList(trustedProxyWarningLogger())

    return trustedProxyList
}

func forwardedClientIpResolver(trustedProxyList []string) melodyhttpmiddleware.ClientIpResolver {
    return melodyhttpmiddleware.NewForwardedClientIpResolver(melodyhttpcontract.ForwardedHeadersPolicy{
        TrustForwardedHeaders: 0 < len(trustedProxyList),
        TrustedProxyList:      trustedProxyList,
    })
}

/* buildTrustedProxyResolver reads the list at build and resolves nothing */
func (instance *Module) buildTrustedProxyResolver() {
    instance.trustedProxyResolver = newTrustedProxyResolver(instance.parameterValue(parameterTrustedProxyList), time.Now)
}

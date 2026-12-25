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

func exampleForwardedHeadersPolicy() melodyhttpcontract.ForwardedHeadersPolicy {
    return melodyhttpcontract.ForwardedHeadersPolicy{
        TrustForwardedHeaders: true,
        TrustedProxies: []string{
            "127.0.0.0/8",
            "::1/128",
            "10.0.0.0/8",
            "172.16.0.0/12",
            "192.168.0.0/16",
        },
    }
}

const trustedProxyRefreshInterval = time.Minute

const trustedProxyFailedLookupRetryInterval = 5 * time.Second

var trustedProxyWarningLogger = melodylogging.EmergencyLogger

const trustedProxyClientIpAttribute = "example.trustedProxy.clientIp"

const trustedProxyLookupTimeout = 2 * time.Second

var trustedProxyLookup = func(host string) ([]string, error) {
    ctx, cancel := context.WithTimeout(context.Background(), trustedProxyLookupTimeout)
    defer cancel()

    return net.DefaultResolver.LookupHost(ctx, host)
}

type trustedProxyResolver struct {
    entryList []string

    mutex               sync.Mutex
    resolver            melodyhttpmiddleware.ClientIpResolver
    nextRefreshAt       time.Time
    refreshing          bool
    lookupFailed        bool
    retries             sync.WaitGroup
    closed              bool
    now                 func() time.Time
    firstResolved       chan struct{}
    firstResolvedOnce   sync.Once
    firstResolutionWait time.Duration
    lastResolved        map[string][]string
}

func (instance *trustedProxyResolver) Close() {
    instance.mutex.Lock()
    instance.closed = true
    instance.mutex.Unlock()

    instance.retries.Wait()
}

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
        lastResolved:        map[string][]string{},
    }
}

func isPrefixOrAddress(entry string) bool {
    if _, prefixErr := netip.ParsePrefix(entry); nil == prefixErr {
        return true
    }

    _, addressErr := netip.ParseAddr(entry)

    return nil == addressErr
}

func (instance *trustedProxyResolver) Resolve(request melodyhttpcontract.Request) string {
    attributes := request.Attributes()
    if nil != attributes {
        if kept, found := attributes.Get(trustedProxyClientIpAttribute); true == found {
            if clientIp, isText := kept.(string); true == isText {
                return clientIp
            }
        }
    }

    clientIp := instance.current(
        request.Runtime(),
        func() melodyloggingcontract.Logger {
            return examplejournal.LoggerOr(request.Runtime(), trustedProxyWarningLogger())
        },
        func() melodyloggingcontract.Logger {
            return applicationLoggerOr(request.Runtime(), trustedProxyWarningLogger())
        },
    )(request)

    if nil != attributes {
        attributes.Set(trustedProxyClientIpAttribute, clientIp)
    }

    return clientIp
}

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

func (instance *trustedProxyResolver) resolvedList(logger melodyloggingcontract.Logger) (trustedProxyList []string, lookupFailed bool) {

    for _, entry := range instance.entryList {
        if true == isPrefixOrAddress(entry) {
            trustedProxyList = append(trustedProxyList, entry)

            continue
        }

        addressList, lookupErr := trustedProxyLookup(entry)
        if nil != lookupErr || 0 == len(addressList) {
            lookupFailed = true

            reportContext := melodyloggingcontract.Context{"key": environmentKeyTrustedProxyList, "entry": entry}
            if nil != lookupErr {
                reportContext["error"] = lookupErr.Error()
            }

            /* a lookup that fails for a while (a resolver down) must not stop believing a balancer that has not moved */
            instance.mutex.Lock()
            lastAddressList := instance.lastResolved[entry]
            instance.mutex.Unlock()

            if 0 < len(lastAddressList) {
                reportContext["lastResolved"] = strings.Join(lastAddressList, ",")
                logger.Warning("trusted proxy entry did not resolve; its last resolution is kept until a lookup answers", reportContext)

                trustedProxyList = append(trustedProxyList, lastAddressList...)

                continue
            }

            logger.Warning("trusted proxy entry names no address; skipped, its header is not believed", reportContext)

            continue
        }

        instance.mutex.Lock()
        instance.lastResolved[entry] = append([]string(nil), addressList...)
        instance.mutex.Unlock()

        trustedProxyList = append(trustedProxyList, addressList...)
    }

    return trustedProxyList, lookupFailed
}

func applicationLoggerOr(runtimeInstance melodycontainercontract.Runtime, fallback melodyloggingcontract.Logger) melodyloggingcontract.Logger {
    logger, resolveErr := melodyruntime.FromRuntime[melodyloggingcontract.Logger](runtimeInstance, melodylogging.ServiceLogger)
    if nil != resolveErr || nil == logger {
        return fallback
    }

    return logger
}

func (instance *Module) trustedProxyList() []string {
    trustedProxyList, _ := instance.trustedProxyResolver.resolvedList(trustedProxyWarningLogger())

    return trustedProxyList
}

func forwardedClientIpResolver(trustedProxyList []string) melodyhttpmiddleware.ClientIpResolver {
    return melodyhttpmiddleware.NewForwardedClientIpResolver(melodyhttpcontract.ForwardedHeadersPolicy{
        TrustForwardedHeaders: 0 < len(trustedProxyList),
        TrustedProxies:        trustedProxyList,
    })
}

func (instance *Module) buildTrustedProxyResolver() {
    instance.trustedProxyResolver = newTrustedProxyResolver(instance.parameterValue(parameterTrustedProxyList), time.Now)
}

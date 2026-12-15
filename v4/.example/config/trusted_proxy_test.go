package config

import (
    "bytes"
    "context"
    "errors"
    nethttp "net/http"
    "net/http/httptest"
    "strings"
    "sync"
    "sync/atomic"
    "testing"
    "time"

    melodycontainer "github.com/precision-soft/melody/v4/container"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    melodylogging "github.com/precision-soft/melody/v4/logging"
    melodyloggingcontract "github.com/precision-soft/melody/v4/logging/contract"
)

func moduleWithTrustedProxyList(t *testing.T, value string) *Module {
    t.Helper()

    moduleInstance := moduleWithEnvironment(t, map[string]string{environmentKeyTrustedProxyList: value})
    moduleInstance.buildTrustedProxyResolver()

    return moduleInstance
}

func TestTrustedProxyList_ResolvesAHostNameAndKeepsAnAddressAsWritten(t *testing.T) {
    trustedProxyList := moduleWithTrustedProxyList(t, " 10.1.2.3 , 192.168.0.0/16,localhost ").trustedProxyList()

    if 3 > len(trustedProxyList) || "10.1.2.3" != trustedProxyList[0] || "192.168.0.0/16" != trustedProxyList[1] {
        t.Fatalf("expected the address and the prefix as written followed by what localhost resolves to, got %v", trustedProxyList)
    }

    resolvedLoopback := false
    for _, entry := range trustedProxyList[2:] {
        if "127.0.0.1" == entry || "::1" == entry {
            resolvedLoopback = true
        }
    }

    if false == resolvedLoopback {
        t.Fatalf("expected localhost to resolve to a loopback address, got %v", trustedProxyList)
    }

    if key := resolvedBudgetKey(t, trustedProxyList, "127.0.0.1", "203.0.113.7"); "203.0.113.7" != key {
        t.Fatalf("expected the resolved loopback to be a trusted proxy, got %q", key)
    }
}

func TestTrustedProxyList_SkipsAndReportsAnEntryThatNamesNothing(t *testing.T) {
    journal := &bytes.Buffer{}
    previous := trustedProxyWarningLogger
    trustedProxyWarningLogger = func() melodyloggingcontract.Logger {
        return melodylogging.NewJsonLogger(journal, melodylogging.JsonLoggerConfig{MinLevel: melodyloggingcontract.LevelDebug})
    }
    t.Cleanup(func() {
        trustedProxyWarningLogger = previous
    })

    trustedProxyList := moduleWithTrustedProxyList(t, "no-such-host.invalid").trustedProxyList()

    if 0 != len(trustedProxyList) {
        t.Fatalf("expected an entry that names nothing to be skipped, got %v", trustedProxyList)
    }

    if false == strings.Contains(journal.String(), "no-such-host.invalid") || false == strings.Contains(journal.String(), environmentKeyTrustedProxyList) {
        t.Fatalf("expected the skipped entry to be reported with its key, got %q", journal.String())
    }

    if key := resolvedBudgetKey(t, trustedProxyList, balancerAddress, "203.0.113.7"); balancerAddress != key {
        t.Fatalf("expected the empty list to charge the peer, got %q", key)
    }
}

func resolverOver(t *testing.T, value string, now func() time.Time) *trustedProxyResolver {
    t.Helper()

    return newTrustedProxyResolver(value, now)
}

func lookupTable(t *testing.T, table map[string][]string) *int {
    t.Helper()

    lookups := 0
    previous := trustedProxyLookup
    trustedProxyLookup = func(host string) ([]string, error) {
        lookups++

        addressList, known := table[host]
        if false == known {
            return nil, errors.New("lookup " + host + ": no such host")
        }

        return addressList, nil
    }
    t.Cleanup(func() {
        trustedProxyLookup = previous
    })

    return &lookups
}

func TestTrustedProxyResolver_ResolvesAtTheFirstRequestAndAgainAfterTheInterval(t *testing.T) {
    table := map[string][]string{"load-balancer": {balancerAddress}}
    lookups := lookupTable(t, table)

    now := time.Date(2026, time.September, 13, 9, 0, 0, 0, time.UTC)
    resolver := resolverOver(t, "load-balancer", func() time.Time { return now })

    if 0 != *lookups {
        t.Fatalf("expected no lookup at build, got %d", *lookups)
    }

    if key := resolver.Resolve(requestForwardedBy(t, balancerAddress, "203.0.113.7")); "203.0.113.7" != key {
        t.Fatalf("expected the balancer to be trusted at the first request, got %q", key)
    }
    if 1 != *lookups {
        t.Fatalf("expected the first request to resolve the name once, got %d lookups", *lookups)
    }

    table["load-balancer"] = []string{"172.18.0.13"}
    now = now.Add(30 * time.Second)
    if key := resolver.Resolve(requestForwardedBy(t, "172.18.0.13", "203.0.113.7")); "172.18.0.13" != key {
        t.Fatalf("expected the restarted balancer to be a stranger inside the interval, got %q", key)
    }
    if 1 != *lookups {
        t.Fatalf("expected no lookup inside the interval, got %d", *lookups)
    }

    now = now.Add(trustedProxyRefreshInterval)
    if key := resolver.Resolve(requestForwardedBy(t, "172.18.0.13", "203.0.113.7")); "203.0.113.7" != key {
        t.Fatalf("expected the restarted balancer to be trusted after the interval, got %q", key)
    }
    if 2 != *lookups {
        t.Fatalf("expected one lookup after the interval, got %d", *lookups)
    }
}

func TestTrustedProxyResolver_RetriesANameThatDidNotResolveAfterFiveSeconds(t *testing.T) {
    journal := &bytes.Buffer{}
    previous := trustedProxyWarningLogger
    trustedProxyWarningLogger = func() melodyloggingcontract.Logger {
        return melodylogging.NewJsonLogger(journal, melodylogging.JsonLoggerConfig{MinLevel: melodyloggingcontract.LevelDebug})
    }
    t.Cleanup(func() {
        trustedProxyWarningLogger = previous
    })

    table := map[string][]string{}
    lookupTable(t, table)

    now := time.Date(2026, time.September, 13, 9, 0, 0, 0, time.UTC)
    resolver := resolverOver(t, "load-balancer", func() time.Time { return now })

    if key := resolver.Resolve(requestForwardedBy(t, balancerAddress, "203.0.113.7")); balancerAddress != key {
        t.Fatalf("expected an unresolved name to trust nothing and charge the peer, got %q", key)
    }
    if false == strings.Contains(journal.String(), "load-balancer") {
        t.Fatalf("expected the unresolved name to be reported, got %q", journal.String())
    }

    table["load-balancer"] = []string{balancerAddress}

    now = now.Add(trustedProxyFailedLookupRetryInterval - time.Second)
    if key := resolver.Resolve(requestForwardedBy(t, balancerAddress, "203.0.113.7")); balancerAddress != key {
        t.Fatalf("expected the failed list held until the retry, got %q", key)
    }

    now = now.Add(time.Second)
    if key := resolver.Resolve(requestForwardedBy(t, balancerAddress, "203.0.113.7")); balancerAddress != key {
        t.Fatalf("expected the request that starts the retry to keep the list in hand, got %q", key)
    }

    resolver.retries.Wait()
    if key := resolver.Resolve(requestForwardedBy(t, balancerAddress, "203.0.113.7")); "203.0.113.7" != key {
        t.Fatalf("expected the name trusted once the retry five seconds after its failed lookup answered, got %q", key)
    }

    if 5*time.Second != trustedProxyFailedLookupRetryInterval {
        t.Fatalf("expected a failed lookup retried after five seconds, got %s", trustedProxyFailedLookupRetryInterval)
    }
}

func TestNewTrustedProxyResolver_RefusesAnEntryThatCanBeNothing(t *testing.T) {
    for _, entry := range []string{"172.18.0.9:80", "[::1]", "172.18.0.9/", "load balancer"} {
        refused := func() (refused bool) {
            defer func() {
                if nil != recover() {
                    refused = true
                }
            }()

            newTrustedProxyResolver(entry, time.Now)

            return false
        }()

        if false == refused {
            t.Fatalf("expected %q to be refused at build", entry)
        }
    }

    for _, entry := range []string{"10.1.2.3", "192.168.0.0/16", "load-balancer", "::1", "fe80::1/64"} {
        newTrustedProxyResolver(entry, time.Now)
    }
}

func TestNewExampleModule_HandsBothBudgetsTheSameTrustedProxyResolver(t *testing.T) {
    moduleInstance := moduleWithTrustedProxyList(t, "10.1.2.3")
    moduleInstance.buildTrustedProxyResolver()

    if nil == moduleInstance.trustedProxyResolver {
        t.Fatal("expected the module to build its resolver")
    }

    if 1 != len(moduleInstance.trustedProxyResolver.entryList) || "10.1.2.3" != moduleInstance.trustedProxyResolver.entryList[0] {
        t.Fatalf("expected the resolver to hold the configured entries, got %v", moduleInstance.trustedProxyResolver.entryList)
    }

    installed := requestBudgetConfig(moduleInstance.trustedProxyResolver).ClientIpResolver
    if nil == installed {
        t.Fatal("expected the request budget to carry a client ip resolver")
    }

    request := requestForwardedBy(t, "10.1.2.3", "203.0.113.7")
    if "203.0.113.7" != installed(request) || "203.0.113.7" != moduleInstance.trustedProxyResolver.Resolve(request) {
        t.Fatalf("expected the budget's resolver and the module's to agree on the client behind the trusted proxy, got %q and %q", installed(request), moduleInstance.trustedProxyResolver.Resolve(request))
    }
}

func slowLookupTable(t *testing.T, delay time.Duration) *atomic.Int64 {
    t.Helper()

    lookups := &atomic.Int64{}
    previous := trustedProxyLookup
    trustedProxyLookup = func(host string) ([]string, error) {
        lookups.Add(1)
        time.Sleep(delay)

        return []string{balancerAddress}, nil
    }
    t.Cleanup(func() {
        trustedProxyLookup = previous
    })

    return lookups
}

func TestTrustedProxyResolver_AConcurrentRequestWaitsForTheFirstLookupAndIsChargedToItsClient(t *testing.T) {
    lookups := slowLookupTable(t, 300*time.Millisecond)
    resolver := resolverOver(t, "load-balancer", time.Now)

    started := make(chan struct{})
    finished := make(chan struct{})
    go func() {
        close(started)
        resolver.Resolve(requestForwardedBy(t, balancerAddress, "203.0.113.7"))
        close(finished)
    }()
    <-started
    time.Sleep(20 * time.Millisecond)

    key := resolver.Resolve(requestForwardedBy(t, balancerAddress, "203.0.113.8"))

    <-finished

    if "203.0.113.8" != key {
        t.Fatalf("a request during the first lookup was charged to %q, wanted the client behind the trusted proxy", key)
    }

    if 1 != lookups.Load() {
        t.Fatalf("two requests during the first resolution ran %d lookups, wanted one", lookups.Load())
    }
}

func TestTrustedProxyResolver_LooksUpOnceAMinuteAndNeverInABurst(t *testing.T) {
    lookups := slowLookupTable(t, 0)

    now := time.Date(2026, time.September, 13, 9, 0, 0, 0, time.UTC)
    resolver := resolverOver(t, "load-balancer", func() time.Time { return now })

    resolver.Resolve(requestForwardedBy(t, balancerAddress, "203.0.113.7"))

    now = now.Add(trustedProxyFailedLookupRetryInterval)
    resolver.Resolve(requestForwardedBy(t, balancerAddress, "203.0.113.7"))
    if 1 != lookups.Load() {
        t.Fatalf("a resolved list was looked up again at the failed lookup's retry, %d lookups", lookups.Load())
    }

    now = now.Add(trustedProxyRefreshInterval - trustedProxyFailedLookupRetryInterval)

    for range 100 {
        resolver.Resolve(requestForwardedBy(t, balancerAddress, "203.0.113.7"))
    }

    if 2 != lookups.Load() {
        t.Fatalf("a hundred requests over a stale list ran %d lookups, wanted two (the first and one refresh)", lookups.Load())
    }

    slow := slowLookupTable(t, 100*time.Millisecond)
    now = now.Add(trustedProxyRefreshInterval)

    var group sync.WaitGroup
    for range 20 {
        group.Add(1)
        go func() {
            defer group.Done()
            resolver.Resolve(requestForwardedBy(t, balancerAddress, "203.0.113.7"))
        }()
    }
    group.Wait()

    if 1 != slow.Load() {
        t.Fatalf("twenty concurrent requests over a stale list ran %d lookups, wanted one", slow.Load())
    }
}

func TestTrustedProxyResolver_AnswersOneRequestTheSameAcrossARefresh(t *testing.T) {
    table := map[string][]string{"load-balancer": {balancerAddress}}
    lookupTable(t, table)

    now := time.Date(2026, time.September, 13, 9, 0, 0, 0, time.UTC)
    resolver := resolverOver(t, "load-balancer", func() time.Time { return now })

    request := requestForwardedBy(t, balancerAddress, "203.0.113.7")
    if key := resolver.Resolve(request); "203.0.113.7" != key {
        t.Fatalf("expected the balancer to be trusted at the first ask, got %q", key)
    }

    table["load-balancer"] = []string{"172.18.0.13"}
    now = now.Add(trustedProxyRefreshInterval)

    if key := resolver.Resolve(request); "203.0.113.7" != key {
        t.Errorf("the second ask of the same request answered %q across a refresh, wanted the first answer", key)
    }

    if key := resolver.Resolve(requestForwardedBy(t, balancerAddress, "203.0.113.7")); balancerAddress != key {
        t.Errorf("a new request after the refresh answered %q, wanted the list as it now is to charge the peer", key)
    }
}

func TestTrustedProxyResolver_ReportsAnEntryThatNamesNothingToTheRequestsLogger(t *testing.T) {
    emergency := &bytes.Buffer{}
    previous := trustedProxyWarningLogger
    trustedProxyWarningLogger = func() melodyloggingcontract.Logger {
        return melodylogging.NewJsonLogger(emergency, melodylogging.JsonLoggerConfig{MinLevel: melodyloggingcontract.LevelDebug})
    }
    t.Cleanup(func() {
        trustedProxyWarningLogger = previous
    })

    lookupTable(t, map[string][]string{"load-balancer": {}})

    journal := &bytes.Buffer{}
    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    t.Cleanup(func() { _ = containerInstance.CloseWithContext(context.Background()) })
    melodycontainer.MustRegister(
        containerInstance,
        melodylogging.ServiceLogger,
        func(resolver melodycontainercontract.Resolver) (melodyloggingcontract.Logger, error) {
            return melodylogging.NewJsonLogger(journal, melodylogging.JsonLoggerConfig{MinLevel: melodyloggingcontract.LevelDebug}), nil
        },
        melodycontainer.RegisterOptions{},
    )

    httpRequest := httptest.NewRequest(nethttp.MethodGet, "/products/", nil)
    httpRequest.RemoteAddr = balancerAddress + ":41234"
    request := melodyhttp.NewRequest(
        httpRequest,
        melodyruntime.NewRun(context.Background(), containerInstance.NewScope()),
        melodyhttp.RequestConfig{
            RequestContext: melodyhttp.NewRequestContext("budget-test", time.Now()),
        },
    )

    resolver := resolverOver(t, "load-balancer", time.Now)
    _ = resolver.Resolve(request)

    if false == strings.Contains(journal.String(), "trusted proxy entry names no address") {
        t.Errorf("the request's logger did not receive the report: %q", journal.String())
    }

    if "" != emergency.String() {
        t.Errorf("the report went to the emergency journal as well: %q", emergency.String())
    }

    if true == strings.Contains(journal.String(), `"error":null`) {
        t.Errorf("a lookup that answered no address carried an error of nil: %q", journal.String())
    }
}

func TestTrustedProxyResolver_ResolvesTheLoggerOnlyWhenTheListIsResolved(t *testing.T) {
    previous := trustedProxyWarningLogger
    var asked int
    trustedProxyWarningLogger = func() melodyloggingcontract.Logger {
        asked++

        return previous()
    }
    t.Cleanup(func() {
        trustedProxyWarningLogger = previous
    })

    lookupTable(t, map[string][]string{"load-balancer": {balancerAddress}})

    now := time.Date(2026, time.September, 13, 9, 0, 0, 0, time.UTC)
    resolver := resolverOver(t, "load-balancer", func() time.Time { return now })

    for index := 0; index < 10; index++ {
        resolver.Resolve(requestForwardedBy(t, balancerAddress, "203.0.113.7"))
    }

    if 1 != asked {
        t.Fatalf("expected the logger asked once, by the request that resolved the list, got %d", asked)
    }
}

func TestTrustedProxyResolver_RetriesAFailedLookupOffTheRequestPath(t *testing.T) {
    previousLookup := trustedProxyLookup
    released := make(chan struct{})
    lookups := make(chan struct{}, 4)
    first := true
    trustedProxyLookup = func(host string) ([]string, error) {
        lookups <- struct{}{}
        if true == first {
            first = false

            return nil, errors.New("no such host")
        }

        <-released

        return []string{balancerAddress}, nil
    }
    t.Cleanup(func() {
        trustedProxyLookup = previousLookup
    })

    now := time.Date(2026, time.September, 13, 9, 0, 0, 0, time.UTC)
    resolver := resolverOver(t, "load-balancer", func() time.Time { return now })
    resolver.Resolve(requestForwardedBy(t, balancerAddress, "203.0.113.7"))
    <-lookups

    now = now.Add(trustedProxyFailedLookupRetryInterval)
    answered := make(chan string, 1)
    go func() {
        answered <- resolver.Resolve(requestForwardedBy(t, balancerAddress, "203.0.113.7"))
    }()

    select {
    case key := <-answered:
        if balancerAddress != key {
            t.Fatalf("expected the list in hand, got %q", key)
        }
    case <-time.After(5 * time.Second):
        t.Fatal("the request waited for the retry's lookup")
    }

    <-lookups
    close(released)
    resolver.retries.Wait()

    if key := resolver.Resolve(requestForwardedBy(t, balancerAddress, "203.0.113.7")); "203.0.113.7" != key {
        t.Fatalf("expected the retried list in hand once its lookup answered, got %q", key)
    }
}

func TestTrustedProxyResolver_ShutdownWaitsForTheRetryAndStartsNoOther(t *testing.T) {
    previousLookup := trustedProxyLookup
    released := make(chan struct{})
    lookups := make(chan struct{}, 4)
    first := true
    trustedProxyLookup = func(host string) ([]string, error) {
        lookups <- struct{}{}
        if true == first {
            first = false

            return nil, errors.New("no such host")
        }

        <-released

        return nil, errors.New("no such host")
    }
    t.Cleanup(func() {
        trustedProxyLookup = previousLookup
    })

    now := time.Date(2026, time.September, 13, 9, 0, 0, 0, time.UTC)
    resolver := resolverOver(t, "load-balancer", func() time.Time { return now })
    resolver.Resolve(requestForwardedBy(t, balancerAddress, "203.0.113.7"))
    <-lookups

    now = now.Add(trustedProxyFailedLookupRetryInterval)
    resolver.Resolve(requestForwardedBy(t, balancerAddress, "203.0.113.7"))
    <-lookups

    registrar := &recordingShutdownRegistrar{}
    (&Module{trustedProxyResolver: resolver}).registerTrustedProxyShutdown(registrar)

    closed := make(chan struct{})
    go func() {
        for _, hook := range registrar.hookList {
            hook(context.Background())
        }
        close(closed)
    }()

    select {
    case <-closed:
        t.Fatal("expected the shutdown to wait for the retry in flight")
    case <-time.After(100 * time.Millisecond):
    }

    close(released)
    <-closed

    now = now.Add(trustedProxyFailedLookupRetryInterval)
    resolver.Resolve(requestForwardedBy(t, balancerAddress, "203.0.113.7"))

    select {
    case <-lookups:
        t.Fatal("expected no retry started after the shutdown")
    case <-time.After(100 * time.Millisecond):
    }
}

func TestRegisterTrustedProxyShutdown_StopsWaitingWhenTheShutdownBudgetEnds(t *testing.T) {
    resolver := resolverOver(t, "", func() time.Time { return time.Now() })
    resolver.retries.Add(1)
    t.Cleanup(resolver.retries.Done)

    registrar := &recordingShutdownRegistrar{}
    (&Module{trustedProxyResolver: resolver}).registerTrustedProxyShutdown(registrar)

    expired, cancel := context.WithCancel(context.Background())
    cancel()

    returned := make(chan struct{})
    go func() {
        registrar.hookList[0](expired)
        close(returned)
    }()

    select {
    case <-returned:
    case <-time.After(2 * time.Second):
        t.Fatal("expected the hook to return once the shutdown's context is done")
    }
}

func TestTrustedProxyResolver_AFirstLookupThatPanicsReleasesTheWaitersAndIsRunAgain(t *testing.T) {
    lookups := &atomic.Int64{}
    entered := make(chan struct{})
    release := make(chan struct{})
    previous := trustedProxyLookup
    trustedProxyLookup = func(host string) ([]string, error) {
        if 1 == lookups.Add(1) {
            close(entered)
            <-release
            panic("lookup panicked")
        }

        return []string{balancerAddress}, nil
    }
    t.Cleanup(func() {
        trustedProxyLookup = previous
    })

    resolver := resolverOver(t, "load-balancer", time.Now)

    go func() {
        defer func() {
            _ = recover()
        }()

        resolver.Resolve(requestForwardedBy(t, balancerAddress, "203.0.113.7"))
    }()
    <-entered

    waiting := make(chan string, 1)
    go func() {
        waiting <- resolver.Resolve(requestForwardedBy(t, balancerAddress, "203.0.113.8"))
    }()

    time.Sleep(20 * time.Millisecond)
    close(release)

    select {
    case key := <-waiting:
        if balancerAddress != key {
            t.Fatalf("expected the waiter answered over no trusted proxy, got %q", key)
        }
    case <-time.After(time.Second):
        t.Fatalf("a request still waits after the first lookup panicked")
    }

    if key := resolver.Resolve(requestForwardedBy(t, balancerAddress, "203.0.113.9")); "203.0.113.9" != key || 2 != lookups.Load() {
        t.Fatalf("expected the next request to resolve the list again, got %q after %d lookups", key, lookups.Load())
    }
}

func TestTrustedProxyResolver_TheWaitForTheFirstLookupIsBounded(t *testing.T) {
    release := make(chan struct{})
    previous := trustedProxyLookup
    trustedProxyLookup = func(host string) ([]string, error) {
        <-release

        return []string{balancerAddress}, nil
    }
    t.Cleanup(func() {
        trustedProxyLookup = previous
    })

    resolver := resolverOver(t, "load-balancer", time.Now)
    if 2*time.Second != resolver.firstResolutionWait {
        t.Fatalf("expected the wait bounded by one lookup timeout per name, got %s", resolver.firstResolutionWait)
    }
    resolver.firstResolutionWait = 50 * time.Millisecond

    finished := make(chan struct{})
    go func() {
        resolver.Resolve(requestForwardedBy(t, balancerAddress, "203.0.113.7"))
        close(finished)
    }()
    defer func() {
        close(release)
        <-finished
    }()
    time.Sleep(20 * time.Millisecond)

    startedAt := time.Now()
    key := resolver.Resolve(requestForwardedBy(t, balancerAddress, "203.0.113.8"))
    if balancerAddress != key || time.Second < time.Since(startedAt) {
        t.Fatalf("expected the waiter answered over no trusted proxy once the wait passed, got %q after %s", key, time.Since(startedAt))
    }
}

func TestTrustedProxyResolver_AFailedLookupKeepsTheLastGoodResolutionAndReportsTheFailure(t *testing.T) {
    journal := &bytes.Buffer{}
    previous := trustedProxyWarningLogger
    trustedProxyWarningLogger = func() melodyloggingcontract.Logger {
        return melodylogging.NewJsonLogger(journal, melodylogging.JsonLoggerConfig{MinLevel: melodyloggingcontract.LevelDebug})
    }
    t.Cleanup(func() {
        trustedProxyWarningLogger = previous
    })

    table := map[string][]string{"load-balancer": {balancerAddress}}
    lookups := lookupTable(t, table)

    now := time.Date(2026, time.September, 13, 9, 0, 0, 0, time.UTC)
    resolver := resolverOver(t, "load-balancer", func() time.Time { return now })

    if key := resolver.Resolve(requestForwardedBy(t, balancerAddress, "203.0.113.7")); "203.0.113.7" != key {
        t.Fatalf("expected the balancer trusted at the first request, got %q", key)
    }

    delete(table, "load-balancer")
    now = now.Add(trustedProxyRefreshInterval)

    if key := resolver.Resolve(requestForwardedBy(t, balancerAddress, "203.0.113.7")); "203.0.113.7" != key {
        t.Fatalf("expected the balancer still trusted under its last good resolution while its lookup fails, got %q", key)
    }
    if 2 != *lookups {
        t.Fatalf("expected the refresh to look the name up again, got %d lookups", *lookups)
    }
    if false == strings.Contains(journal.String(), "load-balancer") || false == strings.Contains(journal.String(), "last") {
        t.Fatalf("expected the failed lookup reported naming the entry and the kept resolution, got %q", journal.String())
    }

    now = now.Add(trustedProxyFailedLookupRetryInterval)
    resolver.Resolve(requestForwardedBy(t, balancerAddress, "203.0.113.7"))
    resolver.retries.Wait()

    if 3 != *lookups {
        t.Fatalf("expected the failed lookup retried after five seconds, got %d lookups", *lookups)
    }
}

package main

import (
    "context"
    "encoding/json"
    "io"
    nethttp "net/http"
    "net/http/cookiejar"
    "net/http/httptest"
    "net/url"
    "os"
    "path/filepath"
    "strings"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/clock"
    "github.com/precision-soft/melody/v4/config"
    configcontract "github.com/precision-soft/melody/v4/config/contract"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/event"
    eventcontract "github.com/precision-soft/melody/v4/event/contract"
    "github.com/precision-soft/melody/v4/exception"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    "github.com/precision-soft/melody/v4/session"
    sessioncontract "github.com/precision-soft/melody/v4/session/contract"
)

const (
    sessionCartKey      = "cart"
    sessionCartValue    = "SKU-1"
    sessionIdentityKey  = "userId"
    sessionIdentity     = "u-1"
    sessionHandlerBody  = "handler-body"
    sessionProbeJoin    = "|"
)

type sessionHarness struct {
    directory   string
    storagePath string
    manager     sessioncontract.Manager
    router      *melodyhttp.Router
}

func newSessionHarness(label string) *sessionHarness {
    return newSessionHarnessWith(label, session.ManagerConfig{})
}

func newSessionHarnessWith(label string, managerConfig session.ManagerConfig) *sessionHarness {
    directory, directoryErr := os.MkdirTemp("", "melody-e2e-v4-"+label)
    if nil != directoryErr {
        fail("v4 session %s: temporary directory: %v", label, directoryErr)
    }

    storagePath := filepath.Join(directory, "sessions.json")
    storage, storageErr := session.NewFileStorage(storagePath, session.FileStorageConfig{})
    if nil != storageErr {
        _ = os.RemoveAll(directory)
        fail("v4 session %s: file storage: %v", label, storageErr)
    }

    return &sessionHarness{
        directory:   directory,
        storagePath: storagePath,
        manager:     session.NewManager(storage, sessionHarnessManagerConfig(managerConfig)),
        router:      melodyhttp.NewRouter(),
    }
}

func sessionHarnessManagerConfig(managerConfig session.ManagerConfig) session.ManagerConfig {
    managerConfig.Ttl = bound.Of(30 * time.Minute)
    managerConfig.OwnsStorage = true

    return managerConfig
}

func (instance *sessionHarness) handle(pattern string, handler httpcontract.Handler) {
    instance.router.Handle(pattern, handler, melodyhttp.RouteOptions{Methods: []string{nethttp.MethodGet}})
}

func (instance *sessionHarness) serve() *httptest.Server {
    return httptest.NewServer(melodyhttp.NewKernel(instance.router, melodyhttp.KernelConfig{}).ServeHttp(newSessionServiceContainer(instance.manager, instance.directory)))
}

func (instance *sessionHarness) close() {
    _ = instance.manager.CloseWithContext(context.Background())
    _ = os.RemoveAll(instance.directory)
}

func (instance *sessionHarness) stored(sessionId string) sessioncontract.Session {
    sessionInstance, sessionErr := instance.manager.Session(newRuntime(), sessionId)
    if nil != sessionErr {
        fail("v4 session: read %q from the manager: %v", sessionId, sessionErr)
    }

    return sessionInstance
}

/* an id is live when the journal's last record for it is a save, else when the snapshot holds it */
func (instance *sessionHarness) fileHolds(sessionId string) bool {
    snapshot, snapshotErr := os.ReadFile(instance.storagePath)
    if nil != snapshotErr && false == os.IsNotExist(snapshotErr) {
        fail("v4 session: read the snapshot at %s: %v", instance.storagePath, snapshotErr)
    }

    live := strings.Contains(string(snapshot), sessionId)

    journal, journalErr := os.ReadFile(instance.storagePath + ".journal")
    if nil != journalErr && false == os.IsNotExist(journalErr) {
        fail("v4 session: read the journal: %v", journalErr)
    }

    for _, line := range strings.Split(string(journal), "\n") {
        record := struct {
            Operation string `json:"operation"`
            Id        string `json:"id"`
        }{}
        if nil != json.Unmarshal([]byte(line), &record) || sessionId != record.Id {
            continue
        }

        live = "delete" != record.Operation
    }

    return live
}

/* in process: no example door writes the session before the sign-in, so a fixation window cannot be opened from outside */
func runSessionRotationCheck() {
    harness := newSessionHarness("rotation")
    defer harness.close()

    harness.handle("/login", func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
        currentSession := requestSession(request)
        currentSession.Set(sessionCartKey, sessionCartValue)
        if saveErr := harness.manager.SaveSession(runtimeInstance, currentSession); nil != saveErr {
            return nil, saveErr
        }

        previousId := currentSession.Id()
        rotated, rotateErr := melodyhttp.RegenerateRequestSession(request)
        if nil != rotateErr {
            return nil, rotateErr
        }
        rotated.Set(sessionIdentityKey, sessionIdentity)

        return sessionProbeResponse(previousId, rotated.Id(), rotated.String(sessionCartKey)), nil
    })
    harness.handle("/whoami", func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
        currentSession := requestSession(request)

        return sessionProbeResponse(currentSession.Id(), currentSession.String(sessionIdentityKey), currentSession.String(sessionCartKey)), nil
    })
    harness.handle("/rotate-without-publishing", func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
        currentSession := requestSession(request)
        abandonedId := currentSession.Id()
        rotated, rotateErr := harness.manager.RegenerateSession(runtimeInstance, currentSession)
        if nil != rotateErr {
            return nil, rotateErr
        }

        return sessionProbeResponse(abandonedId, rotated.Id()), nil
    })

    server := harness.serve()
    defer server.Close()

    serverUrl, _ := url.Parse(server.URL)
    jar, _ := cookiejar.New(nil)
    browser := &nethttp.Client{Jar: jar, Timeout: 10 * time.Second}

    _, loginFields := sessionProbe(browser, server.URL+"/login", "", 3)
    previousId, rotatedId, carriedCart := loginFields[0], loginFields[1], loginFields[2]
    if previousId == rotatedId || sessionCartValue != carriedCart || rotatedId != jarSessionId(jar, serverUrl) {
        fail("v4 session rotation: %q rotated to %q carrying %q, the client holds %q; wanted a fresh id carrying %q and advertised", previousId, rotatedId, carriedCart, jarSessionId(jar, serverUrl), sessionCartValue)
    }
    pass("v4 session rotation (1) changed the id, carried %q over and advertised the rotated id to the client", sessionCartKey)

    if nil != harness.stored(previousId) || true == harness.fileHolds(previousId) {
        fail("v4 session rotation: the pre-rotation id %q is still in the store", previousId)
    }
    if rotatedFromStore := harness.stored(rotatedId); nil == rotatedFromStore || sessionIdentity != rotatedFromStore.String(sessionIdentityKey) || false == harness.fileHolds(rotatedId) {
        fail("v4 session rotation: the rotated session %q is missing or lacks the identity written after the rotation, or is not live on disk", rotatedId)
    }
    pass("v4 session rotation (2) the pre-rotation entry is gone from the store on disk and the rotated one holds the identity")

    _, staleFields := sessionProbe(&nethttp.Client{Timeout: 10 * time.Second}, server.URL+"/whoami", previousId, 3)
    if previousId == staleFields[0] || "" != staleFields[1] || "" != staleFields[2] {
        fail("v4 session rotation: presenting the destroyed id answered %v, wanted a fresh anonymous session", staleFields)
    }
    pass("v4 session rotation (3) presenting the destroyed id yielded a fresh anonymous session")

    unpublishedResponse, unpublishedFields := sessionProbe(browser, server.URL+"/rotate-without-publishing", "", 2)
    abandonedId, unpublishedId := unpublishedFields[0], unpublishedFields[1]
    if rotatedId != abandonedId {
        fail("v4 session rotation: the unpublished rotation abandoned %q, wanted the signed-in id %q", abandonedId, rotatedId)
    }
    if clearing := responseSessionCookie(unpublishedResponse); nil == clearing || "" != clearing.Value || 0 <= clearing.MaxAge {
        fail("v4 session rotation: wanted a clearing session cookie after the unpublished rotation, got %v", clearing)
    }
    if "" != jarSessionId(jar, serverUrl) || nil != harness.stored(abandonedId) || nil != harness.stored(unpublishedId) {
        fail("v4 session rotation: after the unpublished rotation the client holds %q, or the store kept %q or %q", jarSessionId(jar, serverUrl), abandonedId, unpublishedId)
    }
    pass("v4 session rotation (4) an unpublished rotation cleared the client's cookie and stored neither id")

    _, loggedOutFields := sessionProbe(browser, server.URL+"/whoami", "", 3)
    if abandonedId == loggedOutFields[0] || unpublishedId == loggedOutFields[0] || "" != loggedOutFields[1] {
        fail("v4 session rotation: the logged-out client came back as %v", loggedOutFields)
    }
    pass("v4 session rotation (5) the logged-out client came back anonymous under a fresh id")
}

/* a barrier fixes the interleaving: a check moved outside the critical section survives every sequential run */
func runSessionTombstoneCheck() {
    harness := newSessionHarness("tombstone")
    defer harness.close()

    inFlightLoaded := make(chan string, 1)
    sessionEnded := make(chan struct{}, 2)

    harness.handle("/start", func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
        currentSession := requestSession(request)
        currentSession.Set(sessionIdentityKey, sessionIdentity)
        if saveErr := harness.manager.SaveSession(runtimeInstance, currentSession); nil != saveErr {
            return nil, saveErr
        }

        return sessionProbeResponse(currentSession.Id()), nil
    })
    harness.handle("/hold-then-save", func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
        currentSession := requestSession(request)
        currentSession.Set(sessionCartKey, sessionCartValue)
        inFlightLoaded <- currentSession.Id()
        <-sessionEnded

        saveErr := harness.manager.SaveSession(runtimeInstance, currentSession)
        refusal := "not-refused"
        if true == exception.ChainIs(saveErr, session.ErrSessionDeleted) {
            refusal = "refused-as-deleted"
        } else if nil != saveErr {
            refusal = "refused-as-" + saveErr.Error()
        }

        return sessionProbeResponse(currentSession.Id(), refusal, sessionHandlerBody), nil
    })
    harness.handle("/logout", func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
        currentSession := requestSession(request)
        endedId := currentSession.Id()
        currentSession.Clear()

        return sessionProbeResponse(endedId), nil
    })
    harness.handle("/rotate", func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
        previousId := requestSession(request).Id()
        rotated, rotateErr := melodyhttp.RegenerateRequestSession(request)
        if nil != rotateErr {
            return nil, rotateErr
        }

        return sessionProbeResponse(previousId, rotated.Id()), nil
    })

    server := harness.serve()
    defer server.Close()

    anonymous := func() *nethttp.Client {
        return &nethttp.Client{Timeout: 10 * time.Second}
    }

    _, startFields := sessionProbe(anonymous(), server.URL+"/start", "", 1)
    liveId := startFields[0]

    heldResponse := make(chan *nethttp.Response, 1)
    heldFields := make(chan []string, 1)
    go func() {
        response, fields := sessionProbe(anonymous(), server.URL+"/hold-then-save", liveId, 3)
        heldResponse <- response
        heldFields <- fields
    }()

    if inFlightId := <-inFlightLoaded; liveId != inFlightId {
        fail("v4 session tombstone: the in-flight request loaded %q, wanted %q", inFlightId, liveId)
    }
    if _, logoutFields := sessionProbe(anonymous(), server.URL+"/logout", liveId, 1); liveId != logoutFields[0] {
        fail("v4 session tombstone: the logout ended %q, wanted %q", logoutFields[0], liveId)
    }
    sessionEnded <- struct{}{}

    inFlightResponse := <-heldResponse
    inFlightFields := <-heldFields
    if "refused-as-deleted" != inFlightFields[1] {
        fail("v4 session tombstone: the held save answered %q, wanted session.ErrSessionDeleted in its chain", inFlightFields[1])
    }
    pass("v4 session tombstone (1) a save held open across a concurrent delete was refused with session.ErrSessionDeleted")

    if nil != harness.stored(liveId) || true == harness.fileHolds(liveId) {
        fail("v4 session tombstone: the deleted id %q came back into the store", liveId)
    }
    pass("v4 session tombstone (2) the deleted id never reappeared in the store on disk")

    if expiring := responseSessionCookie(inFlightResponse); nethttp.StatusOK != inFlightResponse.StatusCode || sessionHandlerBody != inFlightFields[2] || nil == expiring || "" != expiring.Value || 0 <= expiring.MaxAge {
        fail("v4 session tombstone: the in-flight request answered %d %q with cookie %v, wanted the handler's own response and an expiring cookie", inFlightResponse.StatusCode, inFlightFields[2], expiring)
    }
    pass("v4 session tombstone (3) the client got the expiring cookie and the handler's own response, not a 500")

    _, secondStartFields := sessionProbe(anonymous(), server.URL+"/start", "", 1)
    rotatingId := secondStartFields[0]

    secondHeldFields := make(chan []string, 1)
    go func() {
        _, fields := sessionProbe(anonymous(), server.URL+"/hold-then-save", rotatingId, 3)
        secondHeldFields <- fields
    }()

    if rotatingId != <-inFlightLoaded {
        fail("v4 session tombstone: the second in-flight request loaded the wrong session")
    }
    if _, rotateFields := sessionProbe(anonymous(), server.URL+"/rotate", rotatingId, 2); rotatingId != rotateFields[0] || rotatingId == rotateFields[1] {
        fail("v4 session tombstone: the rotation reported %v, wanted %q rotated to a fresh id", rotateFields, rotatingId)
    }
    sessionEnded <- struct{}{}

    if secondFields := <-secondHeldFields; "refused-as-deleted" != secondFields[1] || true == harness.fileHolds(rotatingId) {
        fail("v4 session tombstone: the save held across a rotation answered %q, or the rotated-away id was written back", secondFields[1])
    }
    pass("v4 session tombstone (4) an id retired by a rotation buys nothing either, the held save refused the same way")
}

func sessionProbeResponse(fields ...string) httpcontract.Response {
    return melodyhttp.TextResponse(nethttp.StatusOK, strings.Join(fields, sessionProbeJoin))
}

func sessionProbe(client *nethttp.Client, requestUrl string, presentedSessionId string, wantedFields int) (*nethttp.Response, []string) {
    request, requestErr := nethttp.NewRequest(nethttp.MethodGet, requestUrl, nil)
    if nil != requestErr {
        fail("v4 session: build the request for %s: %v", requestUrl, requestErr)
    }
    if "" != presentedSessionId {
        request.AddCookie(&nethttp.Cookie{Name: session.DefaultSessionCookieName, Value: presentedSessionId})
    }

    response, responseErr := client.Do(request)
    if nil != responseErr {
        fail("v4 session: %s: %v", requestUrl, responseErr)
    }
    defer response.Body.Close()

    body, _ := io.ReadAll(response.Body)
    fields := strings.Split(string(body), sessionProbeJoin)
    if nethttp.StatusOK != response.StatusCode || wantedFields != len(fields) {
        fail("v4 session: %s answered %d %q, wanted 200 with %d fields", requestUrl, response.StatusCode, body, wantedFields)
    }

    return response, fields
}

func requestSession(request httpcontract.Request) sessioncontract.Session {
    sessionInstance, sessionErr := melodyhttp.RequestSession(request)
    if nil != sessionErr || nil == sessionInstance {
        fail("v4 session: the request carries no session: %v", sessionErr)
    }

    return sessionInstance
}

func responseSessionCookie(response *nethttp.Response) *nethttp.Cookie {
    for _, cookie := range response.Cookies() {
        if session.DefaultSessionCookieName == cookie.Name {
            return cookie
        }
    }

    return nil
}

func jarSessionId(jar nethttp.CookieJar, serverUrl *url.URL) string {
    for _, cookie := range jar.Cookies(serverUrl) {
        if session.DefaultSessionCookieName == cookie.Name {
            return cookie.Value
        }
    }

    return ""
}

func newSessionServiceContainer(manager sessioncontract.Manager, projectDirectory string) containercontract.Container {
    serviceContainer := container.NewContainer(container.ContainerConfig{})

    serviceContainer.MustRegister(logging.ServiceLogger, func(resolver containercontract.Resolver) (loggingcontract.Logger, error) {
        return logging.NewNopLogger(), nil
    }, container.RegisterOptions{})
    serviceContainer.MustRegister(config.ServiceConfig, func(resolver containercontract.Resolver) (configcontract.Configuration, error) {
        environment, environmentErr := config.NewEnvironment(context.Background(), &staticEnvironmentSource{values: map[string]string{config.EnvironmentNameKey: config.EnvironmentDevelopment}})
        if nil != environmentErr {
            return nil, environmentErr
        }

        return config.NewConfiguration(environment, projectDirectory, config.ConfigurationConfig{})
    }, container.RegisterOptions{})
    serviceContainer.MustRegister(session.ServiceSessionManager, func(resolver containercontract.Resolver) (sessioncontract.Manager, error) {
        return manager, nil
    }, container.RegisterOptions{})
    serviceContainer.MustRegister(event.ServiceEventDispatcher, func(resolver containercontract.Resolver) (eventcontract.EventDispatcher, error) {
        return event.NewEventDispatcher(event.EventDispatcherConfig{Clock: clock.NewSystemClock()}), nil
    }, container.RegisterOptions{})

    return serviceContainer
}

type staticEnvironmentSource struct {
    values map[string]string
}

func (instance *staticEnvironmentSource) Load(ctx context.Context) (map[string]string, error) {
    copied := make(map[string]string, len(instance.values))
    for key, value := range instance.values {
        copied[key] = value
    }

    return copied, nil
}

func runSessionOwnTtlCheck() {
    rememberedTtl := 7 * 24 * time.Hour

    harness := newSessionHarnessWith("own-ttl", session.ManagerConfig{MaxSessionTtl: bound.Of(rememberedTtl)})
    defer harness.close()

    harness.handle("/remember", func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
        currentSession := requestSession(request)
        currentSession.Set(sessionIdentityKey, sessionIdentity)

        refused := "accepted"
        if ttlErr := melodyhttp.SetRequestSessionTtl(request, bound.Of(rememberedTtl+time.Hour)); nil != ttlErr {
            refused = "refused"
        }

        if ttlErr := melodyhttp.SetRequestSessionTtl(request, bound.Of(rememberedTtl)); nil != ttlErr {
            return nil, ttlErr
        }

        return sessionProbeResponse(currentSession.Id(), refused), nil
    })
    harness.handle("/forget", func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
        currentSession := requestSession(request)
        currentSession.Set(sessionIdentityKey, sessionIdentity)

        return sessionProbeResponse(currentSession.Id()), nil
    })

    server := harness.serve()
    defer server.Close()

    rememberResponse, rememberFields := sessionProbe(&nethttp.Client{Timeout: 10 * time.Second}, server.URL+"/remember", "", 2)
    rememberedId := rememberFields[0]
    if "refused" != rememberFields[1] {
        fail("v4 session own ttl: a ttl past the maximum was %s, wanted refused", rememberFields[1])
    }
    if cookie := responseSessionCookie(rememberResponse); nil == cookie || rememberedId != cookie.Value || int(rememberedTtl/time.Second) != cookie.MaxAge {
        fail("v4 session own ttl: wanted the session cookie %q with Max-Age %d, got %v", rememberedId, int(rememberedTtl/time.Second), cookie)
    }
    pass("v4 session own ttl (1) a ttl past the maximum was refused and the remembered session's cookie carries Max-Age %d", int(rememberedTtl/time.Second))

    stored, isConcrete := harness.stored(rememberedId).(*session.Session)
    if false == isConcrete || bound.Of(rememberedTtl) != stored.Ttl() || sessionIdentity != stored.String(sessionIdentityKey) || false == harness.fileHolds(rememberedId) {
        fail("v4 session own ttl: the stored session %q reads back as %v, wanted its own ttl %v and the identity, live on disk", rememberedId, harness.stored(rememberedId), rememberedTtl)
    }
    if nil != stored.Get(session.SessionKeyTtl) {
        fail("v4 session own ttl: the stored session hands out %q among its values", session.SessionKeyTtl)
    }
    pass("v4 session own ttl (2) the store on disk read the session back with its own ttl, the key kept out of its values")

    forgetResponse, forgetFields := sessionProbe(&nethttp.Client{Timeout: 10 * time.Second}, server.URL+"/forget", "", 1)
    if cookie := responseSessionCookie(forgetResponse); nil == cookie || forgetFields[0] != cookie.Value || 0 != cookie.MaxAge {
        fail("v4 session own ttl: a session on the manager's ttl wanted a browser-session cookie, got %v", cookie)
    }
    pass("v4 session own ttl (3) a session on the manager's ttl keeps a cookie without Max-Age")
}

func runSessionAbsoluteLifetimeCheck() {
    lifetime := 8 * time.Hour
    frozenClock := clock.NewFrozenClock(time.Date(2026, time.March, 1, 12, 0, 0, 0, time.UTC))

    directory, directoryErr := os.MkdirTemp("", "melody-e2e-v4-absolute-lifetime")
    if nil != directoryErr {
        fail("v4 session absolute lifetime: temporary directory: %v", directoryErr)
    }

    storage, storageErr := session.NewFileStorage(filepath.Join(directory, "sessions.json"), session.FileStorageConfig{Clock: frozenClock})
    if nil != storageErr {
        _ = os.RemoveAll(directory)
        fail("v4 session absolute lifetime: file storage: %v", storageErr)
    }

    harness := &sessionHarness{
        directory:   directory,
        storagePath: filepath.Join(directory, "sessions.json"),
        manager:     session.NewManager(storage, session.ManagerConfig{Ttl: bound.Of(24 * time.Hour), Clock: frozenClock, OwnsStorage: true, AbsoluteLifetime: bound.Of(lifetime)}),
        router:      melodyhttp.NewRouter(),
    }
    defer harness.close()

    harness.handle("/sign-in", func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
        currentSession := requestSession(request)
        currentSession.Set(sessionIdentityKey, sessionIdentity)

        if admitErr := melodyhttp.AdmitRequestSession(request, sessionIdentity); nil != admitErr {
            return nil, admitErr
        }

        return sessionProbeResponse(currentSession.Id()), nil
    })
    harness.handle("/read", func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
        currentSession := requestSession(request)

        return sessionProbeResponse(currentSession.Id(), currentSession.String(sessionIdentityKey)), nil
    })

    server := harness.serve()
    defer server.Close()

    client := &nethttp.Client{Timeout: 10 * time.Second}

    _, signInFields := sessionProbe(client, server.URL+"/sign-in", "", 1)
    signedInId := signInFields[0]

    signedIn, isConcrete := harness.stored(signedInId).(*session.Session)
    if false == isConcrete {
        fail("v4 session absolute lifetime: the signed-in session %q is not stored", signedInId)
    }
    if signedInAt, hasSignedInAt := signedIn.SignedInAt(); false == hasSignedInAt || false == signedInAt.Equal(frozenClock.Now()) {
        fail("v4 session absolute lifetime: wanted the sign-in instant %v stored, got %v %t", frozenClock.Now(), signedInAt, hasSignedInAt)
    }
    pass("v4 session absolute lifetime (1) the sign-in stored its instant")

    frozenClock.Advance(lifetime - time.Second)
    if _, readFields := sessionProbe(client, server.URL+"/read", signedInId, 2); signedInId != readFields[0] || sessionIdentity != readFields[1] {
        fail("v4 session absolute lifetime: a second before the end wanted %q carrying the identity, got %v", signedInId, readFields)
    }
    pass("v4 session absolute lifetime (2) a second before its end the session is read back signed in")

    frozenClock.Advance(2 * time.Second)
    if _, readFields := sessionProbe(client, server.URL+"/read", signedInId, 2); signedInId == readFields[0] || "" != readFields[1] {
        fail("v4 session absolute lifetime: a second past the end wanted a fresh session without the identity, got %v", readFields)
    }
    if nil != harness.stored(signedInId) {
        fail("v4 session absolute lifetime: the store still answers %q past its lifetime", signedInId)
    }
    pass("v4 session absolute lifetime (3) a second past its end the cookie meets a fresh session and the store holds the signed-in one no more")
}

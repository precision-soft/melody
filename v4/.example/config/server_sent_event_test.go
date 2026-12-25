package config

import (
    "context"
    "errors"
    "fmt"
    nethttp "net/http"
    "net/http/httptest"
    "strings"
    "testing"
    "time"

    melodyrueidis "github.com/precision-soft/melody/integrations/rueidis/v4"
    melodywebsocket "github.com/precision-soft/melody/integrations/websocket/v4"
    handlerevent "github.com/precision-soft/melody/v4/.example/handler/event"
    "github.com/precision-soft/melody/v4/.example/persistence"
    "github.com/precision-soft/melody/v4/.example/repository"
    "github.com/precision-soft/melody/v4/.example/subscriber"
    "github.com/precision-soft/melody/v4/bound"
    melodycontainer "github.com/precision-soft/melody/v4/container"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    melodyexception "github.com/precision-soft/melody/v4/exception"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    melodylogging "github.com/precision-soft/melody/v4/logging"
    melodyloggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    melodysession "github.com/precision-soft/melody/v4/session"
    melodysessioncontract "github.com/precision-soft/melody/v4/session/contract"
)

func TestHub_TheRedisBackplaneIsInstalledByTheHubsProvider(t *testing.T) {
    client := redisTestClient(t)

    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    t.Cleanup(func() { _ = containerInstance.CloseWithContext(context.Background()) })
    containerInstance.MustRegister(
        melodylogging.ServiceLogger,
        func(resolver melodycontainercontract.Resolver) (melodyloggingcontract.Logger, error) {
            return melodylogging.NewNopLogger(), nil
        },
        melodycontainer.RegisterOptions{},
    )
    containerInstance.MustRegister(
        melodyrueidis.ServiceConnection,
        func(resolver melodycontainercontract.Resolver) (*melodyrueidis.Connection, error) {
            return melodyrueidis.NewConnection(client, "melody-example-v4", melodyrueidis.ConnectionConfig{}), nil
        },
        melodycontainer.RegisterOptions{},
    )

    moduleInstance := &Module{}
    moduleInstance.redisProvider = melodyrueidis.NewProvider("melody-example-v4", melodyrueidis.ProviderConfig{})
    moduleInstance.registerServerSentEventHubService(containerRegistrar{Container: containerInstance})

    hub := melodycontainer.MustFromResolver[*melodyhttp.ServerSentEventHub](t.Context(), containerInstance, subscriber.ServiceCatalogNotificationHub)

    defer func() {
        recovered := recover()
        if nil == recovered || false == strings.Contains(fmt.Sprint(recovered), "already carries a backplane") {
            t.Fatalf("expected the hub to carry the redis backplane, got %v", recovered)
        }
    }()

    hub.SetBackplane(refusingBackplane{})
}

func TestHub_WithoutRedisTheProviderInstallsNoBackplane(t *testing.T) {
    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    t.Cleanup(func() { _ = containerInstance.CloseWithContext(context.Background()) })
    containerInstance.MustRegister(
        melodylogging.ServiceLogger,
        func(resolver melodycontainercontract.Resolver) (melodyloggingcontract.Logger, error) {
            return melodylogging.NewNopLogger(), nil
        },
        melodycontainer.RegisterOptions{},
    )

    moduleInstance := &Module{}
    moduleInstance.registerServerSentEventHubService(containerRegistrar{Container: containerInstance})

    hub := melodycontainer.MustFromResolver[*melodyhttp.ServerSentEventHub](t.Context(), containerInstance, subscriber.ServiceCatalogNotificationHub)

    /* a hub already carrying a backplane panics on a second one, so an install answered is a hub that carried none */
    defer func() {
        if recovered := recover(); nil != recovered {
            t.Fatalf("expected the hub to carry no backplane without redis, got %v", recovered)
        }
    }()

    hub.SetBackplane(refusingBackplane{})
}

func TestWebsocketModuleConfig_ServesSlashWsUnderItsCountedRouteWithAThirtySecondKeepalive(t *testing.T) {
    streams := websocketModuleConfig().Streams
    if 1 != len(streams) || "/ws" != streams[0].Path || websocketRouteName != streams[0].RouteName {
        t.Fatalf("expected one /ws stream named %s, got %+v", websocketRouteName, streams)
    }

    if bound.Of(30*time.Second) != streams[0].Handler.IdleTimeout {
        t.Fatalf("expected a thirty-second keepalive, got %s", streams[0].Handler.IdleTimeout)
    }
}

func TestWebsocketModuleConfig_TheHubIsTheOneTheContainerPublishes(t *testing.T) {
    registeredHub := melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{})
    t.Cleanup(func() { _ = registeredHub.CloseWithContext(context.Background()) })

    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    containerInstance.MustRegister(
        subscriber.ServiceCatalogNotificationHub,
        func(resolver melodycontainercontract.Resolver) (*melodyhttp.ServerSentEventHub, error) {
            return registeredHub, nil
        },
        melodycontainer.RegisterOptions{},
    )

    hub, hubErr := websocketModuleConfig().Streams[0].Hub(melodyruntime.NewRun(context.Background(), containerInstance.NewScope()))
    if nil != hubErr || registeredHub != hub {
        t.Fatalf("expected the registered hub, got %p %v", hub, hubErr)
    }
}

func TestWebsocketModuleConfig_AnswersTheRefusalWhenTheHubIsNotRegistered(t *testing.T) {
    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})

    hub, hubErr := websocketModuleConfig().Streams[0].Hub(melodyruntime.NewRun(context.Background(), containerInstance.NewScope()))
    if nil == hubErr || nil != hub {
        t.Fatalf("expected the missing hub service refused, got %p %v", hub, hubErr)
    }
}

func TestWebsocketModuleConfig_ResolvesTheTopicFromTheQuery(t *testing.T) {
    resolver := websocketModuleConfig().Streams[0].Handler.TopicResolver
    if nil == resolver {
        t.Fatal("expected the /ws stream to resolve its topic")
    }

    runtimeInstance := melodyruntime.NewRun(context.Background(), melodycontainer.NewContainer(melodycontainer.ContainerConfig{}).NewScope())
    for target, expected := range map[string]string{
        "/ws?topic=user-directory": handlerevent.UserDirectoryTopic,
        "/ws":                      handlerevent.CatalogTopic,
    } {
        request := melodyhttp.NewRequest(httptest.NewRequest(nethttp.MethodGet, target, nil), runtimeInstance, melodyhttp.RequestConfig{RequestContext: melodyhttp.NewRequestContext("topic-test", time.Now())})
        if topic := resolver(request); expected != topic {
            t.Fatalf("%s: expected the topic %q, got %q", target, expected, topic)
        }
    }
}

func TestEventStreamRevision_ReReadsTheDirectoryAndTheSessionStorage(t *testing.T) {
    userRepository, repositoryErr := repository.NewUserRepository(persistence.NewCatalogStorage(nil).WithAccountSeed(), &persistence.CatalogSchema{})
    if nil != repositoryErr {
        t.Fatalf("new user repository: %v", repositoryErr)
    }

    sessionStorage := melodysession.NewInMemoryStorage(melodysession.InMemoryStorageConfig{})

    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    t.Cleanup(func() { _ = containerInstance.CloseWithContext(context.Background()) })
    melodycontainer.MustRegister[repository.UserRepository](containerInstance, repository.ServiceUserRepository, func(resolver melodycontainercontract.Resolver) (repository.UserRepository, error) {
        return userRepository, nil
    }, melodycontainer.RegisterOptions{})
    melodycontainer.MustRegister[melodysessioncontract.Storage](containerInstance, melodysession.ServiceSessionStorage, func(resolver melodycontainercontract.Resolver) (melodysessioncontract.Storage, error) {
        return sessionStorage, nil
    }, melodycontainer.RegisterOptions{})
    runtimeInstance := melodyruntime.NewRun(context.Background(), containerInstance.NewScope())

    if saveErr := sessionStorage.Save(runtimeInstance, "session-live", map[string]any{}, bound.Of(time.Hour), melodysessioncontract.SaveOptions{}); nil != saveErr {
        t.Fatalf("saving the session failed: %v", saveErr)
    }

    revision := moduleWithEnvironment(t, map[string]string{}).eventStreamRevision()

    if user, found, lookupErr := revision.LookupUser(runtimeInstance, "user-2"); nil != lookupErr || false == found || "user-2" != user.Id {
        t.Fatalf("expected the seeded account read from the directory, got %v, %v, %v", user, found, lookupErr)
    }

    if _, found, lookupErr := revision.LookupUser(runtimeInstance, "user-absent"); nil != lookupErr || true == found {
        t.Fatalf("expected an absent account read absent, got %v, %v", found, lookupErr)
    }

    if live, liveErr := revision.SessionLive(runtimeInstance, "session-live"); nil != liveErr || false == live {
        t.Fatalf("expected the stored session read live, got %v, %v", live, liveErr)
    }

    if deleteErr := sessionStorage.Delete(runtimeInstance, "session-live", melodysessioncontract.DeleteOptions{}); nil != deleteErr {
        t.Fatalf("deleting the session failed: %v", deleteErr)
    }

    if live, liveErr := revision.SessionLive(runtimeInstance, "session-live"); nil != liveErr || true == live {
        t.Fatalf("expected the deleted session read ended, got %v, %v", live, liveErr)
    }
}

func TestEventStreamRevision_ReadsTheIntervalFromItsKeyAndKeepsTheReReadOn(t *testing.T) {
    for value, expected := range map[string]time.Duration{"": 15 * time.Second, "2s": 2 * time.Second} {
        revision := moduleWithEnvironment(t, map[string]string{environmentKeyEventStreamRevisionInterval: value}).eventStreamRevision()
        if expected != revision.Interval || true == revision.Disabled || nil == revision.LookupUser || nil == revision.SessionLive {
            t.Errorf("expected %q to give an enabled re-read every %s, got %+v", value, expected, revision)
        }
    }
}

func TestWebsocketRoute_AFullHubIsAnswered429BeforeTheUpgrade(t *testing.T) {
    hub := melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{MaxSubscribers: bound.Of(1)})
    t.Cleanup(func() { _ = hub.CloseWithContext(context.Background()) })

    if _, subscribeErr := hub.Subscribe("held", melodyhttp.SubscribeOptions{}); nil != subscribeErr {
        t.Fatalf("unexpected subscribe error: %v", subscribeErr)
    }

    handler := melodywebsocket.NewStreamHandler(hub, websocketModuleConfig().Streams[0].Handler)

    runtimeInstance := melodyruntime.NewRequest(context.Background(), melodycontainer.NewContainer(melodycontainer.ContainerConfig{}).NewScope())
    httpRequest := httptest.NewRequest(nethttp.MethodGet, "/ws?topic=catalogue", nil)
    httpRequest.Header.Set("Connection", "Upgrade")
    httpRequest.Header.Set("Upgrade", "websocket")
    httpRequest.Header.Set("Sec-WebSocket-Version", "13")
    httpRequest.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
    recorder := httptest.NewRecorder()

    _, handlerErr := handler(runtimeInstance, recorder, melodyhttp.NewRequest(httpRequest, runtimeInstance, melodyhttp.RequestConfig{}))

    var refusal *melodyexception.HttpException
    if false == errors.As(handlerErr, &refusal) || nethttp.StatusTooManyRequests != refusal.StatusCode() {
        t.Fatalf("expected a full hub refused with 429, got %v", handlerErr)
    }

    if nethttp.StatusSwitchingProtocols == recorder.Code || 1 != hub.SubscriberCount("held") {
        t.Fatalf("expected no upgrade and no subscription past the cap, got status %d", recorder.Code)
    }
}

func TestHub_TheProvidersHubRefusesPastThePerProcessStreamCap(t *testing.T) {
    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    t.Cleanup(func() { _ = containerInstance.CloseWithContext(context.Background()) })
    containerInstance.MustRegister(
        melodylogging.ServiceLogger,
        func(resolver melodycontainercontract.Resolver) (melodyloggingcontract.Logger, error) {
            return melodylogging.NewNopLogger(), nil
        },
        melodycontainer.RegisterOptions{},
    )

    moduleInstance := &Module{}
    moduleInstance.registerServerSentEventHubService(containerRegistrar{Container: containerInstance})

    hub := melodycontainer.MustFromResolver[*melodyhttp.ServerSentEventHub](t.Context(), containerInstance, subscriber.ServiceCatalogNotificationHub)

    for index := range handlerevent.StreamCapPerProcess {
        if _, subscribeErr := hub.Subscribe(fmt.Sprintf("topic-%d", index), melodyhttp.SubscribeOptions{}); nil != subscribeErr {
            t.Fatalf("expected subscription %d below the cap admitted, got %v", index, subscribeErr)
        }
    }

    if _, subscribeErr := hub.Subscribe("one-more", melodyhttp.SubscribeOptions{}); false == errors.Is(subscribeErr, melodyhttp.ErrServerSentEventHubFull) {
        t.Fatalf("expected the subscription past StreamCapPerProcess refused as full, got %v", subscribeErr)
    }
}

package config

import (
    "time"

    melodyrueidis "github.com/precision-soft/melody/integrations/rueidis/v4"
    melodywebsocket "github.com/precision-soft/melody/integrations/websocket/v4"
    handlerevent "github.com/precision-soft/melody/v4/.example/handler/event"
    "github.com/precision-soft/melody/v4/.example/route"
    "github.com/precision-soft/melody/v4/.example/security"
    "github.com/precision-soft/melody/v4/.example/subscriber"
    "github.com/precision-soft/melody/v4/bound"
    melodyconfig "github.com/precision-soft/melody/v4/config"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyexception "github.com/precision-soft/melody/v4/exception"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    melodylogging "github.com/precision-soft/melody/v4/logging"
)

/* newServerSentEventHub is the hub's provider: the hub is built where the application's logger exists, and with redis the backplane is installed on it over the connection, whose resolution records the edge that closes the connection after the hub. */
func (instance *Module) newServerSentEventHub(resolver melodycontainercontract.Resolver) (*melodyhttp.ServerSentEventHub, error) {
    logger, loggerErr := melodylogging.LoggerFromResolver(resolver.Runtime().Context(), resolver)
    if nil != loggerErr {
        return nil, loggerErr
    }

    var connection *melodyrueidis.Connection
    if true == instance.redisConfigured() {
        resolvedConnection, connectionErr := redisConnectionFromResolver(resolver)
        if nil != connectionErr {
            return nil, connectionErr
        }

        connection = resolvedConnection
    }

    serverSentEventHub := melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{
        MaxSubscribers: bound.Of(handlerevent.StreamCapPerProcess),
        Logger:         logger,
    })

    if nil != connection {
        melodyrueidis.NewServerSentEventBackplane(connection, serverSentEventHub, melodyrueidis.ServerSentEventBackplaneConfig{
            Logger:                  logger,
            SupportedFormatVersions: melodyconfig.SupportedFormatVersionsFromRuntime(resolver.Runtime()),
        })
    }

    instance.builtServerSentEventHub.Store(serverSentEventHub)

    return serverSentEventHub, nil
}

/* defaultEventStreamRevisionInterval is the default keepalive's, so an open stream is re-read about as often as it is pinged */
const defaultEventStreamRevisionInterval = 15 * time.Second

var eventStreamRevisionIntervalRule = bound.Rule[time.Duration]{
    Default: defaultEventStreamRevisionInterval,
    Minimum: time.Second,
}

/* eventStreamRevision is how the event stream and /ws re-read the account an open stream was authorised on, every APP_EVENT_STREAM_REVISION_INTERVAL, through the directory uncached and the session storage. The off door is Go alone: Disabled: true written here. */
func (instance *Module) eventStreamRevision() handlerevent.StreamRevisionConfig {
    resolved, resolveErr := melodyconfig.ResolveLimitParameter(
        instance.configuration.MustGet(parameterEventStreamRevisionInterval),
        environmentKeyEventStreamRevisionInterval,
        eventStreamRevisionIntervalRule,
    )
    if nil != resolveErr {
        melodyexception.Panic(melodyexception.FromError(resolveErr))
    }

    return handlerevent.StreamRevisionConfig{
        Interval:    resolved.Value,
        LookupUser:  sessionUserLookup,
        SessionLive: security.StoredSessionIsLive,
    }
}

/* websocketRouteName names the /ws route, whose topic StreamTopicGateMiddleware gates, whose connections StreamSlotMiddleware counts in the event stream's slots and whose account StreamRevisionMiddleware re-reads */
const websocketRouteName = route.WebsocketName

/* websocketModuleConfig serves the hub over /ws beside the event stream, on the topic the query names as the event stream reads it, the hub resolved through each connection's runtime since its provider builds it at boot, after the routes are registered. IdleTimeout is written out although thirty seconds is its default: the keepalive ping is the only thing that reaps a tab that went away without a fin. OriginPatterns stays unset on purpose: the upgrade authenticates through the session cookie, which a browser sends cross-site too, so the library's same-origin default is what stops a foreign page riding a visitor's session; a client that sends no Origin header is not origin-checked. */
func websocketModuleConfig() melodywebsocket.ModuleConfig {
    return melodywebsocket.ModuleConfig{
        Streams: []melodywebsocket.StreamConfig{
            {
                Hub:       subscriber.CatalogNotificationHubFromRuntime,
                Path:      route.WebsocketPattern,
                RouteName: websocketRouteName,
                Handler: melodywebsocket.StreamHandlerConfig{
                    TopicResolver: handlerevent.TopicOf,
                    IdleTimeout:   bound.Of(30 * time.Second),
                },
            },
        },
    }
}

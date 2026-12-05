package config

import (
    nethttp "net/http"
    "strconv"

    handlerevent "github.com/precision-soft/melody/v4/.example/handler/event"

    examplejournal "github.com/precision-soft/melody/v4/.example/journal"
    "github.com/precision-soft/melody/v4/.example/reporting"
    melodyapplicationcontract "github.com/precision-soft/melody/v4/application/contract"
    melodyclockcontract "github.com/precision-soft/melody/v4/clock/contract"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    melodyexception "github.com/precision-soft/melody/v4/exception"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
    melodyhttpmiddleware "github.com/precision-soft/melody/v4/http/middleware"
    melodykernelcontract "github.com/precision-soft/melody/v4/kernel/contract"
    melodylogging "github.com/precision-soft/melody/v4/logging"
)

func (instance *Module) RegisterHttpMiddlewares(kernelInstance melodykernelcontract.Kernel, registrar melodyapplicationcontract.HttpMiddlewareRegistrar) {
    registrar.Use(melodyapplicationcontract.MiddlewareRegistration{
        Middlewares: []melodyhttpcontract.Middleware{
            melodyhttpmiddleware.CompressionMiddleware(melodyhttpmiddleware.CompressionConfig{}),
            NewTimingMiddleware(kernelInstance.Clock()),
            NewCatalogJournalFlushMiddleware(),
            /* the gate first, so a refused topic takes no slot */
            handlerevent.StreamTopicGateMiddleware(websocketRouteName),
            handlerevent.StreamSlotMiddleware(instance.eventStreamSlots, websocketRouteName),
            handlerevent.StreamRevisionMiddleware(websocketRouteName, instance.eventStreamRevision()),
        },
    })
}

func NewCatalogJournalFlushMiddleware() melodyhttpcontract.Middleware {
    return func(next melodyhttpcontract.Handler) melodyhttpcontract.Handler {
        return func(runtimeInstance melodycontainercontract.Runtime, writer nethttp.ResponseWriter, request melodyhttpcontract.Request) (melodyhttpcontract.Response, error) {
            response, err := next(runtimeInstance, writer, request)

            trail, trailErr := melodyruntime.FromRuntime[*reporting.RequestReportTrail](
                runtimeInstance,
                reporting.ServiceRequestReportTrail,
            )
            if nil != trailErr {
                return response, journalUnderHandlerError(runtimeInstance, err, "the request report trail could not be resolved", trailErr)
            }

            stagedBeforeFlush := len(trail.Entries())
            summary := trail.Summary()

            flushErr := trail.Flush(runtimeInstance)
            if nil != flushErr {
                return response, journalUnderHandlerError(runtimeInstance, err, "the request report trail could not be flushed", flushErr)
            }

            writtenCount := stagedBeforeFlush - len(trail.Entries())

            if nil != err {
                return response, err
            }

            if nil != response {
                response.Headers().Set("X-Example-Catalog-Changes", strconv.Itoa(writtenCount))
                response.Headers().Set("X-Example-Request-Trail", summary)
            }

            return response, nil
        }
    }
}

func journalUnderHandlerError(runtimeInstance melodycontainercontract.Runtime, handlerErr error, message string, trailErr error) error {
    if nil == handlerErr {
        return trailErr
    }

    examplejournal.LoggerOr(runtimeInstance, melodylogging.EmergencyLogger()).Error(message, melodyexception.LogContext(trailErr, melodyexception.LogContextOptions{}))

    return handlerErr
}

func NewTimingMiddleware(clockInstance melodyclockcontract.Clock) melodyhttpcontract.Middleware {
    return func(next melodyhttpcontract.Handler) melodyhttpcontract.Handler {
        return func(runtimeInstance melodycontainercontract.Runtime, writer nethttp.ResponseWriter, request melodyhttpcontract.Request) (melodyhttpcontract.Response, error) {
            startedAt := clockInstance.Now()

            response, err := next(runtimeInstance, writer, request)
            if nil != err {
                return response, err
            }

            duration := clockInstance.Now().Sub(startedAt).Milliseconds()
            if nil != response {
                response.Headers().Set("X-Example-Duration-Ms", strconv.FormatInt(duration, 10))
            }

            return response, nil
        }
    }
}

var _ melodyapplicationcontract.HttpMiddlewareModule = (*Module)(nil)

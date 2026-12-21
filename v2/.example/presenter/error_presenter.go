package presenter

import (
    "context"
    "errors"
    "fmt"
    "html"
    nethttp "net/http"
    "strings"
    "time"

    melodyconfig "github.com/precision-soft/melody/v2/config"
    melodyconfigcontract "github.com/precision-soft/melody/v2/config/contract"
    melodycontainer "github.com/precision-soft/melody/v2/container"
    melodyexception "github.com/precision-soft/melody/v2/exception"
    melodyexceptioncontract "github.com/precision-soft/melody/v2/exception/contract"
    melodyhttp "github.com/precision-soft/melody/v2/http"
    melodyhttpcontract "github.com/precision-soft/melody/v2/http/contract"
    melodylogging "github.com/precision-soft/melody/v2/logging"
    melodyloggingcontract "github.com/precision-soft/melody/v2/logging/contract"
    melodyruntime "github.com/precision-soft/melody/v2/runtime"
    melodyruntimecontract "github.com/precision-soft/melody/v2/runtime/contract"
    melodyserializer "github.com/precision-soft/melody/v2/serializer"
    melodyvalidation "github.com/precision-soft/melody/v2/validation"
)

type apiResponse struct {
    Success bool             `json:"success"`
    Payload any              `json:"payload"`
    Errors  []string         `json:"errors"`
    Context map[string]any   `json:"context,omitempty"`
    Trace   []map[string]any `json:"trace,omitempty"`
}

func ApiSuccess(
    runtimeInstance melodyruntimecontract.Runtime,
    request melodyhttpcontract.Request,
    statusCode int,
    payload any,
) melodyhttpcontract.Response {
    return buildApiResponse(
        runtimeInstance,
        request,
        statusCode,
        apiResponse{
            Success: true,
            Payload: payload,
            Errors:  []string{},
        },
    )
}

func ApiError(
    runtimeInstance melodyruntimecontract.Runtime,
    request melodyhttpcontract.Request,
    statusCode int,
    errors ...string,
) melodyhttpcontract.Response {
    normalizedErrors := normalizeErrors(errors)

    return buildApiResponse(
        runtimeInstance,
        request,
        statusCode,
        apiResponse{
            Success: false,
            Payload: nil,
            Errors:  normalizedErrors,
            Context: buildErrorContext(request, statusCode, nil, debugMode(runtimeInstance)),
        },
    )
}

/* ApiValidationError renders a refused payload with one errors entry per violated field, so an api client can attach each message to the input that earned it instead of splitting a joined string. */
func ApiValidationError(
    runtimeInstance melodyruntimecontract.Runtime,
    request melodyhttpcontract.Request,
    validationErr error,
) melodyhttpcontract.Response {
    return ApiError(runtimeInstance, request, nethttp.StatusBadRequest, validationErrorMessages(validationErr)...)
}

/* validationErrorMessages answers one message per violation. Each message carries only the field and its sentence — a violation's context, which may name the declaration rather than the input, never reaches the client on this path. Anything that is not a validation collection degrades to its plain message, and an empty collection degrades through normalizeErrors downstream. */
func validationErrorMessages(validationErr error) []string {
    var validationErrors melodyvalidation.ValidationErrors
    if false == errors.As(validationErr, &validationErrors) {
        return []string{errorMessage(validationErr)}
    }

    fieldErrors := make([]string, 0, len(validationErrors))
    for _, validationError := range validationErrors {
        if nil == validationError {
            continue
        }

        fieldErrors = append(fieldErrors, validationError.Error())
    }

    return fieldErrors
}

func errorMessage(errorValue error) string {
    if nil == errorValue {
        return ""
    }

    return errorValue.Error()
}

/* ApiErrorWithErr renders a refusal whose cause the handler holds. The cause travels in the body only under the development environment; for a status of the server's own class it is also journaled here, at error, because the kernel journals a handler's failure only when it is returned, never a Response. A client's own refusal, below 500, is not journaled. */
func ApiErrorWithErr(
    runtimeInstance melodyruntimecontract.Runtime,
    request melodyhttpcontract.Request,
    statusCode int,
    publicMessage string,
    causeErr error,
) melodyhttpcontract.Response {
    normalizedErrors := normalizeErrors([]string{publicMessage})
    debugEnabled := debugMode(runtimeInstance)

    journalServerError(runtimeInstance, request, statusCode, publicMessage, causeErr)

    return buildApiResponse(
        runtimeInstance,
        request,
        statusCode,
        apiResponse{
            Success: false,
            Payload: nil,
            Errors:  normalizedErrors,
            Context: buildErrorContext(request, statusCode, causeErr, debugEnabled),
            Trace:   buildErrorTrace(causeErr, debugEnabled),
        },
    )
}

/* journalServerError writes the one record a 500 answered as a Response leaves: the public message the client read, the route and the cause, through the runtime's logger. The cause is marked logged so a reader further up that files marked errors once does not file it again. The path is URL.Path, since on this major the router matches the decoded path. */
func journalServerError(
    runtimeInstance melodyruntimecontract.Runtime,
    request melodyhttpcontract.Request,
    statusCode int,
    publicMessage string,
    causeErr error,
) {
    if nethttp.StatusInternalServerError > statusCode || nil == causeErr || nil == runtimeInstance {
        return
    }

    logContext := refusalLogContext(request, statusCode, publicMessage, causeErr)

    /* a client that left mid-request is not a failure of the server: the kernel files a returned
       context.Canceled as "request cancelled by client" at warning, and a 500 answered as a Response for
       the same cause — the outbox, storage and two-factor doors run under the request's context — is
       filed the same way, rather than as an error nobody received */
    if true == errors.Is(causeErr, context.Canceled) && true == requestContextIsDone(request) {
        serverErrorLoggerOf(runtimeInstance).Warning("handler answered a server error to a client that left", logContext)
    } else {
        serverErrorLoggerOf(runtimeInstance).Error("handler answered a server error", logContext)
    }

    _ = melodyexception.MarkLogged(causeErr)
}

/* JournalRefusalCause writes the record a refusal below 500 leaves when a step of the server failed behind it: the client keeps the status it earned, and the failure is journaled at error under journalMessage with the route and the cause, marked logged. */
func JournalRefusalCause(
    runtimeInstance melodyruntimecontract.Runtime,
    request melodyhttpcontract.Request,
    statusCode int,
    publicMessage string,
    journalMessage string,
    causeErr error,
) {
    if nil == causeErr || nil == runtimeInstance {
        return
    }

    serverErrorLoggerOf(runtimeInstance).Error(journalMessage, refusalLogContext(request, statusCode, publicMessage, causeErr))

    _ = melodyexception.MarkLogged(causeErr)
}

func refusalLogContext(
    request melodyhttpcontract.Request,
    statusCode int,
    publicMessage string,
    causeErr error,
) melodyexceptioncontract.Context {
    logContext := melodyexception.LogContext(causeErr, map[string]any{
        "statusCode":    statusCode,
        "publicMessage": publicMessage,
    })

    if nil != request && nil != request.HttpRequest() && nil != request.HttpRequest().URL {
        logContext["method"] = request.HttpRequest().Method
        logContext["path"] = request.HttpRequest().URL.Path
    }

    return logContext
}

/* requestContextIsDone answers whether the request's own context has ended, which is how a client that
   went away is told apart from a context.Canceled raised by something else. */
func requestContextIsDone(request melodyhttpcontract.Request) bool {
    if nil == request || nil == request.HttpRequest() || nil == request.HttpRequest().Context() {
        return false
    }

    return nil != request.HttpRequest().Context().Err()
}

/* ApiRefusalOfDecodedBody answers a body a door decoded by hand and could not read: one past the kernel's body limit is the client's too large a payload, answered 413 as the framework answers it on a bind, and any other failure is the client's unreadable json. */
func ApiRefusalOfDecodedBody(
    runtimeInstance melodyruntimecontract.Runtime,
    request melodyhttpcontract.Request,
    decodeErr error,
) melodyhttpcontract.Response {
    var maxBytesErr *nethttp.MaxBytesError
    if true == errors.As(decodeErr, &maxBytesErr) {
        return ApiError(runtimeInstance, request, nethttp.StatusRequestEntityTooLarge, "payload too large")
    }

    return ApiError(runtimeInstance, request, nethttp.StatusBadRequest, "invalid json")
}

/* serverErrorLoggerOf is the logger of the REQUEST, resolved through the runtime, whose scope stamps every record with the request identifier, and the emergency logger when the runtime holds none, since the reason a door answered 500 has to reach some journal. It is resolved here rather than through LoggerFromRuntime, which files an emergency record and answers nil: the fallback is this door's decision. */
func serverErrorLoggerOf(runtimeInstance melodyruntimecontract.Runtime) melodyloggingcontract.Logger {
    logger, resolveErr := melodyruntime.FromRuntime[melodyloggingcontract.Logger](runtimeInstance, melodylogging.ServiceLogger)
    if nil != resolveErr || nil == logger {
        return melodylogging.EmergencyLogger()
    }

    return logger
}

func HtmlError(runtimeInstance melodyruntimecontract.Runtime, request melodyhttpcontract.Request, statusCode int, message string) melodyhttpcontract.Response {
    _ = runtimeInstance

    htmlString := "<!doctype html><html><head><meta charset=\"utf-8\"><meta name=\"viewport\" content=\"width=device-width, initial-scale=1\"><title>Error</title></head><body>"
    htmlString += "<div style=\"max-width:720px;margin:40px auto;font-family:system-ui\">"
    htmlString += "<h1>Request failed</h1>"
    htmlString += "<p>" + html.EscapeString(strings.TrimSpace(message)) + "</p>"
    /* the reference is the identifier the kernel minted, the one the X-Request-Id response header and the journal carry, so a visitor quoting it names the records of this very request */
    if nil != request {
        if requestId := errorContextRequestId(request); "" != requestId {
            htmlString += "<p>Reference: <code>" + html.EscapeString(requestId) + "</code></p>"
        }
    }
    htmlString += "<p><a href=\"/login\">Go to login</a></p>"
    htmlString += "</div></body></html>"

    return melodyhttp.HtmlResponse(statusCode, htmlString)
}

func Redirect(runtimeInstance melodyruntimecontract.Runtime, request melodyhttpcontract.Request, location string) melodyhttpcontract.Response {
    _ = runtimeInstance
    _ = request

    return melodyhttp.RedirectResponse(location, 0)
}

func normalizeErrors(errors []string) []string {
    normalizedErrors := make([]string, 0, len(errors))

    for _, errorValue := range errors {
        errorString := strings.TrimSpace(errorValue)
        if "" == errorString {
            continue
        }

        normalizedErrors = append(normalizedErrors, errorString)
    }

    if 0 == len(normalizedErrors) {
        return []string{"error"}
    }

    return normalizedErrors
}

/* VaryOnAccept names Accept in the Vary of a response the example has just built and whose form it chose by that header, so a shared cache does not serve one client's representation to another. */
func VaryOnAccept(response melodyhttpcontract.Response) melodyhttpcontract.Response {
    response.Headers().Add("Vary", "Accept")

    return response
}

func buildApiResponse(
    runtimeInstance melodyruntimecontract.Runtime,
    request melodyhttpcontract.Request,
    statusCode int,
    payload apiResponse,
) melodyhttpcontract.Response {
    return VaryOnAccept(negotiateApiResponse(runtimeInstance, request, statusCode, payload))
}

func negotiateApiResponse(
    runtimeInstance melodyruntimecontract.Runtime,
    request melodyhttpcontract.Request,
    statusCode int,
    payload apiResponse,
) melodyhttpcontract.Response {
    if nil == runtimeInstance {
        return fallbackJsonResponse(statusCode, payload)
    }

    acceptHeader := ""
    if nil != request && nil != request.HttpRequest() && nil != request.HttpRequest().Header {
        /* every Accept line is joined before parsing: Get answers only the first line of a repeated field, and the accept header is list-typed, so a refusal the client sent on a second line would otherwise vanish */
        acceptHeader = strings.Join(request.HttpRequest().Header.Values("Accept"), ", ")
    }

    serializerManager := melodyserializer.SerializerManagerFromRuntime(runtimeInstance)
    if nil != serializerManager {
        serializerInstance, err := serializerManager.ResolveByAcceptHeader(acceptHeader)

        /* a header that refuses every available media type is answered as not acceptable on the SUCCESS path, as the result handler answers it; a REFUSAL keeps the status it earned, as the framework's error renderer does, since a 401 or a 404 rendered as an empty 406 tells the client nothing. The flag is read off the envelope being rendered, so the two cannot disagree about the path. */
        if true == payload.Success && true == errors.Is(err, melodyserializer.ErrNotAcceptable) {
            return melodyhttp.EmptyResponse(nethttp.StatusNotAcceptable)
        }

        if nil == err && nil != serializerInstance {
            return renderEnvelopeWith(statusCode, payload, serializerInstance)
        }
    }

    serializerInstance := melodyserializer.SerializerFromRuntime(runtimeInstance)
    if nil != serializerInstance {
        return renderEnvelopeWith(statusCode, payload, serializerInstance)
    }

    return fallbackJsonResponse(statusCode, payload)
}

type serializerInstance interface {
    Serialize(value any) ([]byte, error)
    ContentType() string
}

func serializeWith(
    statusCode int,
    payload any,
    serializerInstance serializerInstance,
) melodyhttpcontract.Response {
    serializedBytes, err := serializerInstance.Serialize(payload)
    if nil != err {
        return melodyhttp.JsonErrorResponse(nethttp.StatusInternalServerError, "failed to serialize response")
    }

    response := melodyhttp.NewResponse(statusCode, serializedBytes)
    response.Headers().Set("Content-Type", serializerInstance.ContentType())

    return response
}

func fallbackJsonResponse(statusCode int, payload any) melodyhttpcontract.Response {
    response, err := melodyhttp.JsonResponse(statusCode, payload)
    if nil != err {
        return melodyhttp.JsonErrorResponse(
            nethttp.StatusInternalServerError,
            melodyexception.NewError("failed to build response", map[string]any{}, err).Error(),
        )
    }

    return response
}

/* the debug decision is the kernel environment, as the framework exception listener reads it; when it cannot be determined the presenter emits no cause material */
func debugMode(runtimeInstance melodyruntimecontract.Runtime) bool {
    if nil == runtimeInstance {
        return false
    }

    serviceContainer := runtimeInstance.Container()
    if nil == serviceContainer {
        return false
    }

    configuration, configurationErr := melodycontainer.FromResolver[melodyconfigcontract.Configuration](
        serviceContainer,
        melodyconfig.ServiceConfig,
    )
    if nil != configurationErr || nil == configuration {
        return false
    }

    return melodyconfig.EnvDevelopment == configuration.Kernel().Env()
}

func buildErrorContext(
    request melodyhttpcontract.Request,
    statusCode int,
    causeErr error,
    debugEnabled bool,
) map[string]any {
    context := map[string]any{
        "time":       time.Now().UTC().Format(time.RFC3339Nano),
        "statusCode": statusCode,
    }

    if nil != request && nil != request.HttpRequest() && nil != request.HttpRequest().URL {
        context["method"] = request.HttpRequest().Method
        context["path"] = request.HttpRequest().URL.Path
        context["routeName"] = request.RouteName()
        context["routePattern"] = request.RoutePattern()
        context["requestId"] = errorContextRequestId(request)
        context["params"] = request.Params()
    }

    if nil != causeErr && true == debugEnabled {
        context["error"] = map[string]any{
            "message": causeErr.Error(),
            "type":    fmt.Sprintf("%T", causeErr),
        }
    }

    return context
}

/* errorContextRequestId answers the identifier the kernel minted for the request, the one the X-Request-Id response header carries. The request's own X-Request-Id header is the client's claim: echoing it put a value the caller chose in the envelope beside a response header naming another, and left the envelope empty for every client that sent none. */
func errorContextRequestId(request melodyhttpcontract.Request) string {
    requestContext := request.RequestContext()
    if nil == requestContext {
        return ""
    }

    return requestContext.RequestId()
}

func buildErrorTrace(err error, debugEnabled bool) []map[string]any {
    if nil == err || false == debugEnabled {
        return nil
    }

    trace := make([]map[string]any, 0, 4)

    current := err
    for nil != current {
        trace = append(
            trace,
            map[string]any{
                "message": current.Error(),
                "type":    fmt.Sprintf("%T", current),
            },
        )

        unwrapped := errors.Unwrap(current)
        if nil == unwrapped {
            break
        }

        current = unwrapped
    }

    return trace
}

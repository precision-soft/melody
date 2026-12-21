package presenter

import (
    "context"
    "errors"
    "fmt"
    "html"
    nethttp "net/http"
    "strings"
    "time"

    examplejournal "github.com/precision-soft/melody/v3/.example/journal"
    melodyconfig "github.com/precision-soft/melody/v3/config"
    melodyconfigcontract "github.com/precision-soft/melody/v3/config/contract"
    melodycontainer "github.com/precision-soft/melody/v3/container"
    melodyexception "github.com/precision-soft/melody/v3/exception"
    melodyexceptioncontract "github.com/precision-soft/melody/v3/exception/contract"
    melodyhttp "github.com/precision-soft/melody/v3/http"
    melodyhttpcontract "github.com/precision-soft/melody/v3/http/contract"
    melodylogging "github.com/precision-soft/melody/v3/logging"
    melodyruntimecontract "github.com/precision-soft/melody/v3/runtime/contract"
    melodyserializer "github.com/precision-soft/melody/v3/serializer"
    melodyvalidation "github.com/precision-soft/melody/v3/validation"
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

func ApiErrorWithPayload(
    runtimeInstance melodyruntimecontract.Runtime,
    request melodyhttpcontract.Request,
    statusCode int,
    payload map[string]any,
    errors ...string,
) melodyhttpcontract.Response {
    return buildApiResponse(
        runtimeInstance,
        request,
        statusCode,
        apiResponse{
            Success: false,
            Payload: payload,
            Errors:  normalizeErrors(errors),
            Context: buildErrorContext(request, statusCode, nil, debugMode(runtimeInstance)),
        },
    )
}

/* ApiErrorWithErr journals the cause of a server error itself: the kernel journals only a returned failure, never a Response. */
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

/* journalServerError marks the cause logged, so a reader further up does not file it a second time. */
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

    if true == melodyexception.IsAlreadyLogged(causeErr) {
        return
    }

    logContext := refusalLogContext(request, statusCode, publicMessage, causeErr)

    /* the kernel files a client that left at warning, and a 500 answered for the same cause is filed the same way */
    if true == errors.Is(causeErr, context.Canceled) && true == requestContextIsDone(request) {
        examplejournal.LoggerOr(runtimeInstance, melodylogging.EmergencyLogger()).Warning("handler answered a server error to a client that left", logContext)
    } else {
        examplejournal.LoggerOr(runtimeInstance, melodylogging.EmergencyLogger()).Error("handler answered a server error", logContext)
    }

    _ = melodyexception.MarkLogged(causeErr)
}

/* JournalRefusalCause journals the server failure behind a refusal below 500, which keeps its status. */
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

    examplejournal.LoggerOr(runtimeInstance, melodylogging.EmergencyLogger()).Error(journalMessage, refusalLogContext(request, statusCode, publicMessage, causeErr))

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
        logContext["path"] = melodyhttp.RequestPathAsRouted(request.HttpRequest().URL.EscapedPath())
    }

    return logContext
}

/* requestContextIsDone tells a client that left from a context.Canceled raised by something else. */
func requestContextIsDone(request melodyhttpcontract.Request) bool {
    if nil == request || nil == request.HttpRequest() || nil == request.HttpRequest().Context() {
        return false
    }

    return nil != request.HttpRequest().Context().Err()
}

/* ApiRefusalOfInvalidBody validates again what the door normalised: the binding validated the body as sent, where padding could satisfy a rule. */
func ApiRefusalOfInvalidBody(
    runtimeInstance melodyruntimecontract.Runtime,
    request melodyhttpcontract.Request,
    body any,
) melodyhttpcontract.Response {
    validationErr := melodyvalidation.ValidatorMustFromContainer(runtimeInstance.Container()).Validate(body)
    if nil == validationErr {
        return nil
    }

    return ApiRefusal(runtimeInstance, request, nethttp.StatusBadRequest, "validation failed", validationErr)
}

func ApiRefusalOfDecodedBody(
    runtimeInstance melodyruntimecontract.Runtime,
    request melodyhttpcontract.Request,
    decodeErr error,
) melodyhttpcontract.Response {
    var maxBytesErr *nethttp.MaxBytesError
    if true == errors.As(decodeErr, &maxBytesErr) {
        return ApiError(runtimeInstance, request, nethttp.StatusRequestEntityTooLarge, "payload too large")
    }

    return ApiRefusal(runtimeInstance, request, nethttp.StatusBadRequest, "invalid json", decodeErr)
}

/* ApiRefusal keeps the decoder's diagnosis out of the public message, since it names internals. */
func ApiRefusal(
    runtimeInstance melodyruntimecontract.Runtime,
    request melodyhttpcontract.Request,
    statusCode int,
    publicMessage string,
    causeErr error,
) melodyhttpcontract.Response {
    fieldErrors, carriesValidation := validationErrorMessages(causeErr)
    if true == carriesValidation {
        return ApiError(runtimeInstance, request, statusCode, fieldErrors...)
    }

    return ApiErrorWithErr(runtimeInstance, request, statusCode, publicMessage, causeErr)
}

/* validationErrorMessages leaves out a violation's context, which may name the declaration rather than the input. */
func validationErrorMessages(refusalErr error) ([]string, bool) {
    validationErrors, carriesValidation := validationErrorsOf(refusalErr)
    if false == carriesValidation {
        return nil, false
    }

    fieldErrors := make([]string, 0, len(validationErrors))
    for _, validationError := range validationErrors {
        if nil == validationError {
            continue
        }

        fieldErrors = append(fieldErrors, validationError.Error())
    }

    if 0 == len(fieldErrors) {
        return nil, false
    }

    return fieldErrors, true
}

func validationErrorsOf(refusalErr error) (melodyvalidation.ValidationErrors, bool) {
    var validationErrors melodyvalidation.ValidationErrors
    if true == errors.As(refusalErr, &validationErrors) {
        return validationErrors, true
    }

    httpException := melodyexception.AsHttpException(refusalErr)
    if nil == httpException {
        return nil, false
    }

    contextValue, exists := httpException.Context()["validationErrors"]
    if false == exists {
        return nil, false
    }

    validationErrors, isCollection := contextValue.(melodyvalidation.ValidationErrors)
    if false == isCollection {
        return nil, false
    }

    return validationErrors, true
}

func HtmlError(runtimeInstance melodyruntimecontract.Runtime, request melodyhttpcontract.Request, statusCode int, message string) melodyhttpcontract.Response {
    _ = runtimeInstance

    htmlString := "<!doctype html><html><head><meta charset=\"utf-8\"><meta name=\"viewport\" content=\"width=device-width, initial-scale=1\"><title>Error</title></head><body>"
    htmlString += "<div style=\"max-width:720px;margin:40px auto;font-family:system-ui\">"
    htmlString += "<h1>Request failed</h1>"
    htmlString += "<p>" + html.EscapeString(strings.TrimSpace(message)) + "</p>"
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

/* VaryOnAccept takes a response just built: Add would repeat an Accept its Vary already holds. */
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
        /* Get answers only the first line of a repeated Accept */
        acceptHeader = strings.Join(request.HttpRequest().Header.Values("Accept"), ", ")
    }

    serializerManager := melodyserializer.SerializerManagerFromRuntime(runtimeInstance)
    if nil != serializerManager {
        serializerInstance, err := serializerManager.ResolveByAcceptHeader(acceptHeader)

        /* only a success is answered 406: a refusal keeps the status it earned, as in the framework's error renderer */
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

/* errorContextRequestId answers the id the kernel minted, never the X-Request-Id the client claims. */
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

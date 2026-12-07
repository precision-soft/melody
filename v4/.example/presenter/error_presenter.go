package presenter

import (
    "context"
    "errors"
    "fmt"
    "html"
    nethttp "net/http"
    "strings"
    "time"

    examplejournal "github.com/precision-soft/melody/v4/.example/journal"
    "github.com/precision-soft/melody/v4/.example/route"
    melodyconfig "github.com/precision-soft/melody/v4/config"
    melodyconfigcontract "github.com/precision-soft/melody/v4/config/contract"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    melodyexception "github.com/precision-soft/melody/v4/exception"
    melodyexceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
    melodylogging "github.com/precision-soft/melody/v4/logging"
    melodysecurity "github.com/precision-soft/melody/v4/security"
    melodyserializer "github.com/precision-soft/melody/v4/serializer"
    melodyvalidation "github.com/precision-soft/melody/v4/validation"
)

/* ApiResponse is the envelope every api door answers */
type ApiResponse[Payload any] struct {
    Success bool             `json:"success"`
    Payload Payload          `json:"payload"`
    Errors  []string         `json:"errors"`
    Context map[string]any   `json:"context,omitempty"`
    Trace   []map[string]any `json:"trace,omitempty"`
}

/* RefusalPayload is the payload of a refusal that tells the client what to present next; every other refusal answers a null payload. */
type RefusalPayload struct {
    Factor string `json:"factor"`
}

/* DeletionPayload is the payload of every delete door. */
type DeletionPayload struct {
    Deleted bool `json:"deleted"`
}

const (
    RefusalFactorTotp     = "totp"
    RefusalFactorPassword = "password"
)

func ApiSuccess(
    runtimeInstance melodycontainercontract.Runtime,
    request melodyhttpcontract.Request,
    statusCode int,
    payload any,
) melodyhttpcontract.Response {
    return buildApiResponse(
        runtimeInstance,
        request,
        statusCode,
        ApiResponse[any]{
            Success: true,
            Payload: payload,
            Errors:  []string{},
        },
    )
}

func ApiError(
    runtimeInstance melodycontainercontract.Runtime,
    request melodyhttpcontract.Request,
    statusCode int,
    errors ...string,
) melodyhttpcontract.Response {
    normalizedErrors := normalizeErrors(errors)

    return buildApiResponse(
        runtimeInstance,
        request,
        statusCode,
        ApiResponse[any]{
            Success: false,
            Payload: nil,
            Errors:  normalizedErrors,
            Context: buildErrorContext(request, statusCode, nil, debugMode(runtimeInstance)),
        },
    )
}

/* ApiRefusalOfError renders an error the kernel raised */
func ApiRefusalOfError(
    runtimeInstance melodycontainercontract.Runtime,
    request melodyhttpcontract.Request,
    refusalErr error,
    unavailableRetryAfter time.Duration,
) melodyhttpcontract.Response {
    if true == errors.Is(refusalErr, melodysecurity.ErrSecondFactorRequired) {
        return ApiErrorWithPayload(runtimeInstance, request, nethttp.StatusUnauthorized, RefusalPayload{Factor: RefusalFactorTotp}, melodysecurity.ErrSecondFactorRequired.Error())
    }

    if true == melodyexception.AnswersUnavailable(refusalErr) {
        response := ApiErrorWithErr(runtimeInstance, request, nethttp.StatusServiceUnavailable, "service unavailable", refusalErr)

        melodyhttp.SetRetryAfter(response, unavailableRetryAfter)

        return response
    }

    statusCode := nethttp.StatusInternalServerError
    message := "internal server error"
    httpException := melodyexception.AsHttpException(refusalErr)
    if nil != httpException {
        statusCode = httpException.StatusCode()
        message = httpException.Message()
    }

    response := ApiErrorWithErr(runtimeInstance, request, statusCode, message, refusalErr)

    /* the envelope replaces the framework's rendering, so it carries the refusal's Retry-After and WWW-Authenticate itself */
    melodyhttp.SetRetryAfter(response, httpException.RetryAfter())
    melodyhttp.SetChallenge(response, httpException.Challenge())

    return response
}

/* ApiErrorWithPayload renders a refusal that tells the client how to go on: the payload names what the client must present next, beside the public message. */
func ApiErrorWithPayload(
    runtimeInstance melodycontainercontract.Runtime,
    request melodyhttpcontract.Request,
    statusCode int,
    payload RefusalPayload,
    errors ...string,
) melodyhttpcontract.Response {
    return buildApiResponse(
        runtimeInstance,
        request,
        statusCode,
        ApiResponse[any]{
            Success: false,
            Payload: payload,
            Errors:  normalizeErrors(errors),
            Context: buildErrorContext(request, statusCode, nil, debugMode(runtimeInstance)),
        },
    )
}

/* ApiErrorWithErr renders a refusal whose cause the handler holds */
func ApiErrorWithErr(
    runtimeInstance melodycontainercontract.Runtime,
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
        ApiResponse[any]{
            Success: false,
            Payload: nil,
            Errors:  normalizedErrors,
            Context: buildErrorContext(request, statusCode, causeErr, debugEnabled),
            Trace:   buildErrorTrace(causeErr, debugEnabled),
        },
    )
}

/* journalServerError writes the one record a 500 answered as a Response leaves: the public message, the route and the cause */
func journalServerError(
    runtimeInstance melodycontainercontract.Runtime,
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

    /* a client that left mid-request is not a server failure */
    if true == errors.Is(causeErr, context.Canceled) && true == requestContextIsDone(request) {
        examplejournal.LoggerOr(runtimeInstance, melodylogging.EmergencyLogger()).Warning("handler answered a server error to a client that left", logContext)
    } else {
        examplejournal.LoggerOr(runtimeInstance, melodylogging.EmergencyLogger()).Error("handler answered a server error", logContext)
    }

    _ = melodyexception.MarkLogged(causeErr)
}

/* JournalRefusalCause writes the record a refusal below 500 leaves when a step of the server failed behind it */
func JournalRefusalCause(
    runtimeInstance melodycontainercontract.Runtime,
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
    logContext := melodyexception.LogContext(causeErr, melodyexception.LogContextOptions{
        Extra: map[string]any{
            "statusCode":    statusCode,
            "publicMessage": publicMessage,
        },
    })

    if nil != request && nil != request.HttpRequest() && nil != request.HttpRequest().URL {
        logContext["method"] = request.HttpRequest().Method
        logContext["path"] = melodyhttp.RequestPathAsRouted(request.HttpRequest().URL.EscapedPath())
    }

    return logContext
}

/* requestContextIsDone answers whether the request's own context has ended, telling a client that left from a context.Canceled raised by something else. */
func requestContextIsDone(request melodyhttpcontract.Request) bool {
    if nil == request || nil == request.HttpRequest() || nil == request.HttpRequest().Context() {
        return false
    }

    return nil != request.HttpRequest().Context().Err()
}

/* ApiRefusalOfInvalidBody validates a body the door normalised after the binding validated it as sent, and answers the refusal ApiRefusal renders for it, or nil for a valid body: the value the door stores is then the value the rules were checked against, and a name of two runes padded with a space cannot be stored as one. */
func ApiRefusalOfInvalidBody(
    runtimeInstance melodycontainercontract.Runtime,
    request melodyhttpcontract.Request,
    body any,
) melodyhttpcontract.Response {
    validationErr := melodyvalidation.ValidatorMustFromRuntime(runtimeInstance).Validate(runtimeInstance, body, melodyvalidation.ValidateOptions{})
    if nil == validationErr {
        return nil
    }

    return ApiRefusal(runtimeInstance, request, nethttp.StatusBadRequest, "validation failed", validationErr)
}

/* ApiJsonErrorResponder is the ErrorResponder every json door of the example hands melodyhttp.JsonHandler */
func ApiJsonErrorResponder(
    runtimeInstance melodycontainercontract.Runtime,
    request melodyhttpcontract.Request,
    refusal melodyhttp.JsonHandlerRefusal,
) (melodyhttpcontract.Response, error) {
    return ApiRefusal(runtimeInstance, request, refusal.Status, refusal.Message, refusal.Cause), nil
}

/* ApiRefusal renders a refusal a json-binding door made before the handler ran, the decoder's or the validator's */
func ApiRefusal(
    runtimeInstance melodycontainercontract.Runtime,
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

/* validationErrorMessages answers one message per violation, and whether the refusal carried a collection at all, which keeps a refusal without one on the generic-message path */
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

    contextValue, exists := httpException.Context()[melodyexception.ContextKeyValidationErrors]
    if false == exists {
        return nil, false
    }

    validationErrors, isCollection := contextValue.(melodyvalidation.ValidationErrors)
    if false == isCollection {
        return nil, false
    }

    return validationErrors, true
}

func HtmlError(runtimeInstance melodycontainercontract.Runtime, request melodyhttpcontract.Request, statusCode int, message string) melodyhttpcontract.Response {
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
    htmlString += "<p><a href=\"" + html.EscapeString(route.LoginPagePattern) + "\">Go to login</a></p>"
    htmlString += "</div></body></html>"

    return melodyhttp.HtmlResponse(statusCode, htmlString)
}

func Redirect(runtimeInstance melodycontainercontract.Runtime, request melodyhttpcontract.Request, location string) melodyhttpcontract.Response {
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

func buildApiResponse(
    runtimeInstance melodycontainercontract.Runtime,
    request melodyhttpcontract.Request,
    statusCode int,
    payload ApiResponse[any],
) melodyhttpcontract.Response {
    if nil == runtimeInstance {
        return fallbackJsonResponse(statusCode, payload)
    }

    acceptHeader := ""
    if nil != request && nil != request.HttpRequest() && nil != request.HttpRequest().Header {
        /* every Accept line is joined before parsing: Get answers only the first line of a repeated field, and the accept header is list-typed */
        acceptHeader = strings.Join(request.HttpRequest().Header.Values("Accept"), ", ")
    }

    serializerManager, serializerManagerErr := melodyserializer.SerializerManagerFromRuntime(runtimeInstance)
    if nil == serializerManagerErr && nil != serializerManager {
        serializerInstance, err := serializerManager.ResolveByAcceptHeader(acceptHeader)

        /* a refusal keeps its status: a 401 or 404 rendered as an empty 406 tells the client nothing */
        if true == payload.Success && true == errors.Is(err, melodyserializer.ErrNotAcceptable) {
            return melodyhttp.EmptyResponse(nethttp.StatusNotAcceptable)
        }

        if nil == err && nil != serializerInstance {
            return renderEnvelopeWith(statusCode, payload, serializerInstance)
        }
    }

    serializerInstance, serializerErr := melodyserializer.SerializerFromRuntime(runtimeInstance)
    if nil == serializerErr && nil != serializerInstance {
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
func debugMode(runtimeInstance melodycontainercontract.Runtime) bool {
    configuration, configurationErr := melodyruntime.FromRuntime[melodyconfigcontract.Configuration](runtimeInstance, melodyconfig.ServiceConfig)
    if nil != configurationErr || nil == configuration {
        return false
    }

    return melodyconfig.EnvironmentDevelopment == configuration.Kernel().Environment()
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
        context["parameters"] = request.Parameters()
    }

    if nil != causeErr && true == debugEnabled {
        context["error"] = map[string]any{
            "message": causeErr.Error(),
            "type":    fmt.Sprintf("%T", causeErr),
        }
    }

    return context
}

/* errorContextRequestId answers the identifier the kernel minted for the request, the one the X-Request-Id response header carries */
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

package http

import (
    "fmt"
    "html"
    "mime"
    nethttp "net/http"
    "sort"
    "strings"
    "time"

    "github.com/precision-soft/melody/v4/clock"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    "github.com/precision-soft/melody/v4/internal"
    "github.com/precision-soft/melody/v4/internal/plaintext"
    "github.com/precision-soft/melody/v4/serializer"
    serializercontract "github.com/precision-soft/melody/v4/serializer/contract"
)

/* errorResponseTime reads the kernel's clock, the one every other answer of the request is stamped by, the wall clock when the runtime carries none */
func errorResponseTime(runtimeInstance containercontract.Runtime) time.Time {
    if true == exception.IsNil(runtimeInstance) {
        return time.Now()
    }

    kernelClock, clockErr := clock.ClockFromRuntime(runtimeInstance)
    if nil != clockErr || true == exception.IsNil(kernelClock) {
        return time.Now()
    }

    return kernelClock.Now()
}

/* an Accept refusing every media type keeps the error's status and is served the default json body: the error status is the signal, so no 406 masks it */
func renderErrorResponse(
    runtimeInstance containercontract.Runtime,
    request httpcontract.Request,
    statusCode int,
    message string,
    payloadExtras map[string]any,
) httpcontract.Response {
    requestId := requestIdFromRequest(request)

    var response httpcontract.Response

    if true == PrefersHtml(request) {
        htmlBody := "<!doctype html><html><head><meta charset=\"utf-8\"><title>Melody Error</title></head><body>" +
            "<h1>Error</h1>" +
            "<p>Status: " + fmt.Sprintf("%d", statusCode) + "</p>" +
            "<p>Message: " + html.EscapeString(message) + "</p>" +
            "<p>Request-Id: " + html.EscapeString(requestId) + "</p>" +
            htmlErrorDetails(payloadExtras) +
            "</body></html>"

        response = HtmlResponse(statusCode, htmlBody)
    } else {
        errorObject := map[string]any{
            errorResponseKeyMessage: message,
        }

        payload := make(map[string]any, len(payloadExtras)+4)
        for key, value := range payloadExtras {
            if true == isErrorObjectKey(key) {
                errorObject[key] = value

                continue
            }

            payload[key] = value
        }

        payload[errorResponseKeyStatus] = statusCode
        payload[errorResponseKeyTime] = errorResponseTime(runtimeInstance).Format(time.RFC3339)
        payload[errorResponseKeyError] = errorObject
        if "" != requestId {
            payload[errorResponseKeyRequestId] = requestId
        }

        response = renderNegotiatedErrorPayload(runtimeInstance, request, statusCode, message, payload)
    }

    if "" != requestId && "" == response.Headers().Get(HeaderRequestId) {
        response.Headers().Set(HeaderRequestId, requestId)
    }

    return response
}

/* htmlErrorDetails lists the entries the json and plain bodies carry, escaped, so an html client loses no validation error or client-facing code; a value whose String or Error panics leaves the list out */
func htmlErrorDetails(payloadExtras map[string]any) (details string) {
    if 0 == len(payloadExtras) {
        return ""
    }

    defer func() {
        if nil != recover() {
            details = ""
        }
    }()

    options := plaintext.DefaultOptions()
    options.LabelKeys = true
    walk := plaintext.NewWalk(options, nil)

    keys := make([]string, 0, len(payloadExtras))
    for key := range payloadExtras {
        keys = append(keys, key)
    }
    sort.Strings(keys)

    for _, key := range keys {
        walk.Entry(key, payloadExtras[key])
    }

    return "<pre>" + html.EscapeString(strings.Join(walk.Lines(), "\n")) + "</pre>"
}

func isErrorObjectKey(key string) bool {
    switch key {
    case errorResponseKeyCode, errorResponseKeyKey, errorResponseKeyParameters, errorResponseKeyContext, errorResponseKeyCause:
        return true
    }

    return false
}

func renderNegotiatedErrorPayload(
    runtimeInstance containercontract.Runtime,
    request httpcontract.Request,
    statusCode int,
    message string,
    payload map[string]any,
) httpcontract.Response {
    /* resolved quietly: a runtime without a serializer manager keeps its error bodies json, and a record per rendered error would let a refused request write to the log */
    serializerManager := (*serializer.SerializerManager)(nil)
    if nil != runtimeInstance {
        serializerManager, _ = runtime.FromRuntime[*serializer.SerializerManager](runtimeInstance, serializer.ServiceSerializerManager)
    }

    if nil == serializerManager {
        return jsonErrorResponseFromPayload(statusCode, message, payload)
    }

    /* every resolution failure falls back the same way, the not-acceptable refusal included */
    serializerInstance, err := serializerManager.ResolveByAcceptHeader(joinedAcceptHeader(request))
    if nil != err || nil == serializerInstance {
        return jsonErrorResponseFromPayload(statusCode, message, payload)
    }

    if true == isPlainTextMediaType(serializerInstance.ContentType()) {
        if response, rendered := plainTextErrorResponseSafely(statusCode, message, payload, serializerInstance.ContentType()); true == rendered {
            return response
        }

        return jsonErrorResponseFromPayload(statusCode, message, payload)
    }

    serializedBytes, serializeErr := serializeErrorPayloadSafely(serializerInstance, payload)
    if nil != serializeErr {
        return jsonErrorResponseFromPayload(statusCode, message, payload)
    }

    response := NewResponse(statusCode, serializedBytes)
    response.headers.Set("Content-Type", serializerInstance.ContentType())

    return response
}

func jsonErrorResponseFromPayload(statusCode int, message string, payload map[string]any) httpcontract.Response {
    jsonResponse, jsonErr := JsonResponse(statusCode, payload)
    if nil == jsonErr {
        return jsonResponse
    }

    return JsonErrorResponse(statusCode, message)
}

/* as the success path does */
func joinedAcceptHeader(request httpcontract.Request) string {
    if true == exception.IsNil(request) {
        return ""
    }

    httpRequest := request.HttpRequest()
    if nil == httpRequest || nil == httpRequest.Header {
        return ""
    }

    return strings.Join(httpRequest.Header.Values("Accept"), ", ")
}

func requestIdFromRequest(request httpcontract.Request) string {
    if true == exception.IsNil(request) {
        return ""
    }

    requestContext := request.RequestContext()
    if nil == requestContext {
        return ""
    }

    return requestContext.RequestId()
}

/* serializeErrorPayloadSafely contains a serializer that panics, since the renderer runs inside the kernel's recovery defer; the panic is answered as an error and the json fallback serves the page. */
func serializeErrorPayloadSafely(serializerInstance serializercontract.Serializer, payload any) (serializedBytes []byte, serializeErr error) {
    defer func() {
        recoveredValue := recover()
        if nil == recoveredValue {
            return
        }

        serializedBytes = nil
        serializeErr = exception.NewError(
            "error payload serialization panicked",
            exceptioncontract.Context{
                "value": internal.DescribeRecoveredValue(recoveredValue),
            },
            nil,
        )
    }()

    return serializerInstance.Serialize(payload)
}

/* isPlainTextMediaType answers whether a serializer's content type is text/plain, whatever its parameters, so an application's own text serializer takes the same door as the framework's. */
func isPlainTextMediaType(contentType string) bool {
    mediaType, _, err := mime.ParseMediaType(contentType)
    if nil != err {
        return false
    }

    return "text/plain" == mediaType
}

/* a control character in the message is spelled as its escape, so the message stays one line */
func plainTextErrorResponse(statusCode int, message string, payload map[string]any, contentType string) httpcontract.Response {
    options := plaintext.DefaultOptions()
    options.LabelKeys = true
    walk := plaintext.NewWalk(options, []string{fmt.Sprintf("%d %s", statusCode, internal.EscapeControlCharacters(message))})

    remaining := make(map[string]any, len(payload))
    for key, value := range payload {
        remaining[key] = value
    }
    delete(remaining, errorResponseKeyStatus)

    /* the error object carries the message the first line already names; its other entries are listed beside the envelope's */
    if errorObject, isMap := remaining[errorResponseKeyError].(map[string]any); true == isMap {
        delete(remaining, errorResponseKeyError)
        for key, value := range errorObject {
            if errorResponseKeyMessage == key {
                continue
            }

            remaining[key] = value
        }
    }

    for _, leadingKey := range []string{errorResponseKeyRequestId, errorResponseKeyTime} {
        value, exists := remaining[leadingKey]
        if false == exists {
            continue
        }

        walk.Entry(leadingKey, value)
        delete(remaining, leadingKey)
    }

    keys := make([]string, 0, len(remaining))
    for key := range remaining {
        keys = append(keys, key)
    }
    sort.Strings(keys)

    for _, key := range keys {
        walk.Entry(key, remaining[key])
    }

    response := NewResponse(statusCode, []byte(strings.Join(walk.Lines(), "\n")+"\n"))
    response.headers.Set("Content-Type", contentType)

    return response
}

/* plainTextErrorResponseSafely contains a value whose String or Error panics, since the renderer runs inside the kernel's recovery defer; it answers false and the caller serves the json body instead */
func plainTextErrorResponseSafely(statusCode int, message string, payload map[string]any, contentType string) (response httpcontract.Response, rendered bool) {
    defer func() {
        if nil != recover() {
            response = nil
            rendered = false
        }
    }()

    return plainTextErrorResponse(statusCode, message, payload, contentType), true
}

/* setResponseHeader sets one header on a rendered response, whose headers may be nil */
func setResponseHeader(response httpcontract.Response, name string, value string) {
    headers := response.Headers()
    if nil == headers {
        headers = make(nethttp.Header)
    }

    headers.Set(name, value)
    response.SetHeaders(headers)
}

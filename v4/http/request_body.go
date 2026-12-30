package http

import (
    "bytes"
    "encoding"
    "encoding/json"
    "errors"
    "fmt"
    "io"
    "math"
    "mime"
    nethttp "net/http"
    "reflect"
    "strings"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    "github.com/precision-soft/melody/v4/internal"
    "github.com/precision-soft/melody/v4/validation"
)

/* jsonWhitespace is the insignificant whitespace RFC 8259 allows around a value */
const jsonWhitespace = " \t\r\n"

/* ErrRequestBodyTooLarge heads the cause chain of every 413 the framework answers for a body past its cap, the net/http MaxBytesError behind it when one was raised, so a listener matches one error whatever read raised it. */
var ErrRequestBodyTooLarge = errors.New("request body too large")

/* newRequestBodyTooLargeError builds the 413 of a body past its cap, the read's own error, when there is one, kept behind the sentinel */
func newRequestBodyTooLargeError(maxBodyBytes int, readErr error) error {
    cause := ErrRequestBodyTooLarge
    if nil != readErr {
        cause = fmt.Errorf("%w: %w", ErrRequestBodyTooLarge, readErr)
    }

    refusal := exception.NewHttpError(nethttp.StatusRequestEntityTooLarge, exception.HttpErrorConfig{Message: "payload too large", Cause: cause})
    refusal.SetContextValue("maxBodyBytes", maxBodyBytes)

    return refusal
}

/* ErrUnsupportedMediaType heads the cause chain of the 415 a json binding answers for a body whose Content-Type is missing or names neither application/json nor a +json type. */
var ErrUnsupportedMediaType = errors.New("unsupported media type")

/* newUnsupportedMediaTypeError builds the 415 of a body a json binding does not read, the stated Content-Type in its context */
func newUnsupportedMediaTypeError(contentType string) error {
    refusal := exception.NewHttpError(nethttp.StatusUnsupportedMediaType, exception.HttpErrorConfig{Message: "unsupported media type", Cause: ErrUnsupportedMediaType})
    refusal.SetContextValue("contentType", internal.BoundDiagnosticText(contentType))

    return refusal
}

/* isJsonMediaType admits application/json and every application/<name>+json type with well-formed parameters; a missing or malformed Content-Type is not one */
func isJsonMediaType(contentType string) bool {
    mediaType, _, parseErr := mime.ParseMediaType(contentType)
    if nil != parseErr {
        return false
    }

    if "application/json" == mediaType {
        return true
    }

    subtype, isApplication := strings.CutPrefix(mediaType, "application/")

    return true == isApplication && len("+json") < len(subtype) && true == strings.HasSuffix(subtype, "+json")
}

func (instance *Request) BindJson(target any) error {
    return bindJsonBody(instance, target, RouteProtection(instance).JsonMediaTypeUnchecked)
}

/* bindJsonBody is the json-reading half Request.BindJson and JsonHandler share: the 415 of a body that is not json, unless mediaTypeUnchecked, the configured limit with its 413, the decoder's diagnosis as the refusal's cause, and the empty-body refusal. */
func bindJsonBody(instance httpcontract.Request, target any, mediaTypeUnchecked bool) error {
    if nil == target {
        return exception.NewError("bind target is nil", map[string]any{}, nil)
    }

    if nil == instance.HttpRequest() || nil == instance.HttpRequest().Body {
        return exception.NewHttpException(400, "invalid request body")
    }

    /* a cross-site form or no-cors fetch can send text/plain or no type without a preflight, so only a json type is read */
    if false == mediaTypeUnchecked {
        /* a second Content-Type line is refused, so no intermediary reading another line disagrees with the one judged here */
        contentTypeList := instance.HttpRequest().Header.Values("Content-Type")
        if 1 != len(contentTypeList) || false == isJsonMediaType(contentTypeList[0]) {
            return newUnsupportedMediaTypeError(strings.Join(contentTypeList, ", "))
        }
    }

    maxBytes := instance.MaxBodyBytes()

    limitedReader := io.LimitReader(instance.HttpRequest().Body, overCapAllowance(maxBytes))
    bodyBytes, err := io.ReadAll(limitedReader)
    if nil != err {
        if true == bodyReadPastCap(err) {
            return newRequestBodyTooLargeError(maxBytes, err)
        }

        /* the cause tells a body that stopped arriving from one that never parsed; the response is the same */
        return exception.NewHttpError(nethttp.StatusBadRequest, exception.HttpErrorConfig{Message: "bad request", Cause: err})
    }

    _ = instance.HttpRequest().Body.Close()
    restoreRequestBody(instance.HttpRequest(), bodyBytes, maxBytes)

    /* a literal null decodes into no value: a struct target keeps its zero value and a nilable one stays nil, so it is refused as the empty body is */
    if 0 == len(bodyBytes) || "null" == string(bytes.Trim(bodyBytes, jsonWhitespace)) {
        return exception.NewHttpException(400, "empty request body")
    }

    if maxBytes < len(bodyBytes) {
        return newRequestBodyTooLargeError(maxBytes, nil)
    }

    err = json.Unmarshal(bodyBytes, target)
    if nil != err {
        return invalidJsonError(err)
    }

    return nil
}

func (instance *Request) BindJsonAndValidate(target any) error {
    bindJsonErr := instance.BindJson(target)
    if nil != bindJsonErr {
        return bindJsonErr
    }

    return validateBoundBody(instance.runtimeInstance, target)
}

/* invalidJsonError names the field of another json type to the client, as a validation error is; the cause carries the decoder's own diagnosis for the journal */
func invalidJsonError(err error) error {
    httpException := exception.NewHttpError(nethttp.StatusBadRequest, exception.HttpErrorConfig{Message: "invalid json", Cause: err})

    var typeErr *json.UnmarshalTypeError
    if false == errors.As(err, &typeErr) || "" == typeErr.Field || nil == typeErr.Type {
        return httpException
    }

    expected := expectedJsonType(typeErr.Type)
    if "" == expected {
        return httpException
    }

    httpException.SetContext(
        map[string]any{
            exception.ContextKeyValidationErrors: validation.ValidationErrors{
                validation.NewValidationError(typeErr.Field, "this field must be "+expected, validation.ErrorJsonTypeMismatch, nil),
            },
        },
    )

    return httpException
}

/* expectedJsonType answers the empty string for a type that reads its own json, whose wire shape its go kind does not tell */
func expectedJsonType(goType reflect.Type) string {
    if true == reflect.PointerTo(goType).Implements(reflect.TypeFor[json.Unmarshaler]()) || true == reflect.PointerTo(goType).Implements(reflect.TypeFor[encoding.TextUnmarshaler]()) {
        return ""
    }

    switch goType.Kind() {
    case reflect.String:
        return "a string"
    case reflect.Bool:
        return "a boolean"
    case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64, reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
        return "a whole number in range"
    case reflect.Float32, reflect.Float64:
        return "a number in range"
    case reflect.Slice, reflect.Array:
        return "a list"
    case reflect.Struct, reflect.Map:
        return "an object"
    default:
        return ""
    }
}

/* validateBoundBody is the validation half every json-binding door shares, so each attaches the collection under the validationErrors key. */
func validateBoundBody(runtimeInstance containercontract.Runtime, target any) error {
    validatorInstance := validation.ValidatorMustFromRuntime(runtimeInstance)

    return boundBodyValidationAnswer(validatorInstance.Validate(runtimeInstance, target, validation.ValidateOptions{}))
}

/* boundBodyValidationAnswer answers the client's 400 for validation errors alone; any other error of the validator, the refusal of a runtime carrying no context, is a server failure and travels as a plain error, so it answers 500 and is journaled as one. */
func boundBodyValidationAnswer(validationError error) error {
    if nil == validationError {
        return nil
    }

    validationErrors, ok := validationError.(validation.ValidationErrors)
    if false == ok {
        return exception.NewError("the request body could not be validated", nil, validationError)
    }

    httpException := exception.BadRequest("validation failed")

    /* the ContextKeyValidationErrors key is the public half of the exception's context, which the exception listener projects into the response body */
    httpException.SetContext(
        map[string]any{
            exception.ContextKeyValidationErrors: validationErrors,
        },
    )

    return httpException
}

/* bodyReadPastCap answers whether a body read failed on the cap: net/http's MaxBytesError, or the 413 an earlier framework read left in place of a body it found past the cap */
func bodyReadPastCap(readErr error) bool {
    var maxBytesError *nethttp.MaxBytesError

    return true == exception.ChainAs(readErr, &maxBytesError) || true == exception.ChainIs(readErr, ErrRequestBodyTooLarge)
}

/* overCapAllowance answers the bytes a body read under the cap is allowed: one byte past the cap tells an at-cap body from an oversized one, saturating at the top of the int64 range */
func overCapAllowance(maxBodyBytes int) int64 {
    allowance := int64(maxBodyBytes)
    if allowance < math.MaxInt64 {
        allowance++
    }

    return allowance
}

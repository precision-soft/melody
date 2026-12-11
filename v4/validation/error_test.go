package validation

import (
    "encoding/json"
    "strings"
    "testing"

    "github.com/precision-soft/melody/v4/exception"
)

func TestValidationError_ToExceptionErrorDoesNotAliasTheContext(t *testing.T) {
    validationError := NewValidationError("field", "message", "code", map[string]any{"actual": 42})

    exceptionErr := validationError.ToExceptionError()

    melodyError, ok := exceptionErr.(*exception.Error)
    if false == ok {
        t.Fatalf("expected *exception.Error, got %T", exceptionErr)
    }

    nested, ok := melodyError.Context()["context"].(map[string]any)
    if false == ok {
        t.Fatalf("expected the nested validation context to be present")
    }

    nested["actual"] = "mutated"

    if 42 != validationError.Context()["actual"] {
        t.Fatalf("external mutation reached the validation error's internal context: %v", validationError.Context()["actual"])
    }
}

func TestValidationErrors_MarshalJsonRendersTheStructure(t *testing.T) {
    validationErrors := ValidationErrors{
        NewValidationError("name", "is required", "required", nil),
        NewValidationError("age", "must be numeric", "numeric", map[string]any{"actual": "abc"}),
    }

    encoded, marshalErr := json.Marshal(validationErrors)
    if nil != marshalErr {
        t.Fatalf("unexpected marshal error: %v", marshalErr)
    }

    var decoded []map[string]any
    if unmarshalErr := json.Unmarshal(encoded, &decoded); nil != unmarshalErr {
        t.Fatalf("unexpected unmarshal error: %v", unmarshalErr)
    }

    if 2 != len(decoded) {
        t.Fatalf("expected two structured entries, got %d", len(decoded))
    }

    if "name" != decoded[0]["field"] || "is required" != decoded[0]["message"] || "required" != decoded[0]["code"] {
        t.Fatalf("expected the first entry structured, got %v", decoded[0])
    }

    if "abc" != decoded[1]["context"].(map[string]any)["actual"] {
        t.Fatalf("expected the second entry's context, got %v", decoded[1])
    }
}

func TestValidationError_AnErrorWithoutContextAnswersNothingRatherThanAnEmptyMap(t *testing.T) {
    validationError := NewValidationError("field", "message", "code", nil)

    if nil != validationError.Context() {
        t.Fatalf("expected no context rather than an empty map, got %#v", validationError.Context())
    }

    payload, marshalErr := json.Marshal(validationError)
    if nil != marshalErr {
        t.Fatalf("unexpected marshal error: %v", marshalErr)
    }

    if true == strings.Contains(string(payload), "context") {
        t.Fatalf("expected the absent context to be omitted from the payload, got %s", payload)
    }
}

func TestValidationErrors_AnEmptyCollectionRendersAsNothing(t *testing.T) {
    var empty ValidationErrors

    if "" != empty.Error() {
        t.Fatalf("expected an empty collection to render as nothing, got %q", empty.Error())
    }

    if "" != (ValidationErrors{}).Error() {
        t.Fatalf("expected an empty non-nil collection to render as nothing, got %q", ValidationErrors{}.Error())
    }
}

func TestValidationErrors_RenderTheirMembersInAStableOrder(t *testing.T) {
    forward := ValidationErrors{
        NewValidationError("zebra", "last", "code", nil),
        NewValidationError("alpha", "first", "code", nil),
    }

    reversed := ValidationErrors{
        NewValidationError("alpha", "first", "code", nil),
        NewValidationError("zebra", "last", "code", nil),
    }

    if forward.Error() != reversed.Error() {
        t.Fatalf("expected the rendering to be order-independent, got %q and %q", forward.Error(), reversed.Error())
    }

    if false == strings.HasPrefix(forward.Error(), "alpha: first") {
        t.Fatalf("expected the rendering to be sorted, got %q", forward.Error())
    }
}

func TestValidationErrors_ATypedNilEntryIsSkippedRatherThanDereferenced(t *testing.T) {
    var absentError *ValidationError

    errors := ValidationErrors{absentError}

    if true == errors.HasRuleWiringError() {
        t.Fatalf("expected a typed-nil entry to blame nothing")
    }

    projected := errors.WithoutRuleWiringContext()
    if 1 != len(projected) {
        t.Fatalf("expected the entry to keep its position, got %d", len(projected))
    }
}

func TestValidationErrors_ANilElementIsSkippedByErrorAndMarshalJson(t *testing.T) {
    var typedNil *ValidationError

    errors := ValidationErrors{
        NewValidationError("name", "is required", "notBlank", nil),
        nil,
        typedNil,
    }

    if "name: is required" != errors.Error() {
        t.Fatalf("expected the nil elements skipped, got %q", errors.Error())
    }

    encoded, marshalErr := json.Marshal(errors)
    if nil != marshalErr {
        t.Fatalf("unexpected marshal error: %v", marshalErr)
    }

    if `[{"field":"name","message":"is required","code":"notBlank"}]` != string(encoded) {
        t.Fatalf("expected the nil elements skipped, got %s", encoded)
    }
}

func TestValidationErrors_HasErrorsSkipsANilElementAsErrorAndMarshalJsonDo(t *testing.T) {
    var typedNil *ValidationError

    for name, collection := range map[string]ValidationErrors{"untyped nil": {nil}, "typed nil": {typedNil}} {
        if true == collection.HasErrors() {
            t.Fatalf("%s: expected no errors reported for a collection of nil elements", name)
        }
    }

    if false == (ValidationErrors{nil, &ValidationError{}}).HasErrors() {
        t.Fatalf("expected an element beside a nil one reported")
    }
}

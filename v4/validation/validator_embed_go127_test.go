//go:build go1.27 && goexperiment.jsonv2

package validation

import (
    "encoding/json"
    "reflect"
    "slices"
    "strings"
    "testing"
)

type embedOptionLine struct {
    Label string `json:"label" validate:"notBlank"`
}

type embedOptionRequest struct {
    Name  string                      `json:"name" validate:"notBlank"`
    Line  embedOptionLine             `json:",embed"`
    Extra map[string]*embedOptionLine `json:",embed" validate:"notEmpty"`
}

func TestValidate_AFieldUnderTheEmbedOptionIsNamedAsThePayloadSpellsIt(t *testing.T) {
    var request embedOptionRequest
    if unmarshalErr := json.Unmarshal([]byte(`{"name":"a","home":{"label":""}}`), &request); nil != unmarshalErr {
        t.Fatalf("unexpected unmarshal error: %v", unmarshalErr)
    }

    validationErr := NewValidator(ValidatorConfig{}).Validate(testValidationRuntime(), request, ValidateOptions{})
    errors, isValidationErrors := validationErr.(ValidationErrors)
    if false == isValidationErrors {
        t.Fatalf("expected validation errors, got %T %v", validationErr, validationErr)
    }

    fields := make([]string, 0, len(errors))
    for _, fieldError := range errors {
        fields = append(fields, fieldError.Field())
    }

    if false == reflect.DeepEqual([]string{"home.label", "label"}, slices.Sorted(slices.Values(fields))) {
        t.Fatalf("expected the embedded members named under the parent, got %v", fields)
    }
}

func TestValidate_TheRulesOfAnEmbeddedMapJudgeTheMembersItHolds(t *testing.T) {
    request := embedOptionRequest{Name: "a", Line: embedOptionLine{Label: "b"}}

    validationErr := NewValidator(ValidatorConfig{}).Validate(testValidationRuntime(), request, ValidateOptions{})
    errors, isValidationErrors := validationErr.(ValidationErrors)
    if false == isValidationErrors || 1 != len(errors) || "Extra" != errors[0].Field() {
        t.Fatalf("expected the map's own rule alone, got %v", validationErr)
    }
}

func TestVerifyType_FollowsAnEmbeddedMap(t *testing.T) {
    type refused struct {
        Count int `json:"count" validate:"notBlank"`
    }

    type request struct {
        Extra map[string]refused `json:",embed" validate:"min=1"`
    }

    verifyErr := NewValidator(ValidatorConfig{}).VerifyType(reflect.TypeFor[request]())
    if nil == verifyErr {
        t.Fatalf("expected the type refused")
    }

    var faults []string
    for _, fault := range verifiedTypeFaults(t, verifyErr) {
        faults = append(faults, fault["field"].(string))
    }

    if false == reflect.DeepEqual([]string{"Extra", "[].count"}, slices.Sorted(slices.Values(faults))) {
        t.Fatalf("expected the map and its element named, got %s", strings.Join(faults, ", "))
    }
}

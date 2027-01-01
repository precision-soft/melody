package validation

import (
    "encoding/json"
    "errors"
    "fmt"
    "math"
    "reflect"
    "runtime"
    "strconv"
    "strings"
    "sync"
    "sync/atomic"
    "testing"
    "time"
    "unicode/utf8"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/precision-soft/melody/v4/internal/testhelper"
    validationcontract "github.com/precision-soft/melody/v4/validation/contract"
)

type testPayload struct {
    Email string `json:"email" validate:"notBlank,email"`
    Name  string `json:"name" validate:"notBlank,min=3,max=10"`
}

type customPayload struct {
    Code string `json:"code" validate:"my_custom"`
}

type customConstraint struct{}

func (instance *customConstraint) Validate(validationContext validationcontract.ValidationContext, value any) validationcontract.ValidationError {
    stringValue, ok := value.(string)
    if false == ok {
        return NewValidationError("", "invalid type", "invalid_type", nil)
    }

    if "ABC" != stringValue {
        return NewValidationError(
            "",
            "must be abc",
            "not_abc",
            map[string]any{
                "expected": "ABC",
                "actual":   stringValue,
            },
        )
    }

    return nil
}

type payloadWithUnknownRule struct {
    Name string `json:"name" validate:"unknownRule"`
}

type payloadWithMalformedGreaterThan struct {
    Quantity int `json:"quantity" validate:"greaterThan(value=abc)"`
}

type payloadWithMalformedMinLength struct {
    Name string `json:"name" validate:"min(value=notanumber)"`
}

type payloadWithFractionalMaxLength struct {
    Name string `json:"name" validate:"max(value=3.9)"`
}

type payloadWithJsonName struct {
    Value string `json:"my_value" validate:"notBlank"`
}

type payloadWithPrivateField struct {
    value string `validate:"notBlank"`
    Name  string `validate:"notBlank"`
}

type payloadWithIgnoredTag struct {
    Name string `validate:"-"`
}

type payloadWithRegex struct {
    Value string `validate:"regex(pattern=^abc$)"`
}

type payloadWithRegexCommaInCharClass struct {
    Value string `validate:"regex(pattern=^[a,b]$)"`
}

type payloadWithRegexCommaInQuantifier struct {
    Value string `validate:"regex(pattern=^a{1,2}$)"`
}

type payloadWithRegexShorthand struct {
    Value string `validate:"regex=^abc$"`
}

type payloadWithRegexShorthandCommaInCharClass struct {
    Value string `validate:"regex=^[a,b]$"`
}

type payloadWithRegexShorthandCommaInQuantifier struct {
    Value string `validate:"regex=^a{1,2}$"`
}

type payloadWithInvalidTag struct {
    Name string `validate:"min(1))"`
}

type payloadWithLessThan struct {
    Quantity int `json:"quantity" validate:"lessThan(value=100)"`
}

type payloadWithLessThanShorthand struct {
    Quantity int `json:"quantity" validate:"lessThan=100"`
}

func requireNoValidationErrors(t *testing.T, err error) {
    t.Helper()

    if nil == err {
        return
    }

    t.Fatalf("expected no validation errors, got: %s", err.Error())
}

func requireValidationErrors(t *testing.T, err error) ValidationErrors {
    t.Helper()

    if nil == err {
        t.Fatalf("expected validation errors")
    }

    validationErrors, ok := err.(ValidationErrors)
    if false == ok {
        t.Fatalf("expected ValidationErrors type, got: %T", err)
    }

    if false == validationErrors.HasErrors() {
        t.Fatalf("expected validation errors")
    }

    return validationErrors
}

func TestValidator_DetectsErrors(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})

    payload := testPayload{}

    err := validatorInstance.Validate(testValidationRuntime(), payload, ValidateOptions{})
    validationErrors := requireValidationErrors(t, err)

    if len(validationErrors) < 2 {
        t.Fatalf("expected at least 2 errors, got %d", len(validationErrors))
    }
}

func TestValidator_AcceptsValidData(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})

    payload := testPayload{
        Email: "user@example.com",
        Name:  "John Doe",
    }

    err := validatorInstance.Validate(testValidationRuntime(), payload, ValidateOptions{})
    requireNoValidationErrors(t, err)
}

func TestValidator_LessThanIsEnforcedAndNotUnknownRule(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})

    requireValidationErrors(t, validatorInstance.Validate(testValidationRuntime(), payloadWithLessThan{Quantity: 100}, ValidateOptions{}))
    requireValidationErrors(t, validatorInstance.Validate(testValidationRuntime(), payloadWithLessThan{Quantity: 150}, ValidateOptions{}))
    requireNoValidationErrors(t, validatorInstance.Validate(testValidationRuntime(), payloadWithLessThan{Quantity: 99}, ValidateOptions{}))

    requireValidationErrors(t, validatorInstance.Validate(testValidationRuntime(), payloadWithLessThanShorthand{Quantity: 150}, ValidateOptions{}))
    requireNoValidationErrors(t, validatorInstance.Validate(testValidationRuntime(), payloadWithLessThanShorthand{Quantity: 99}, ValidateOptions{}))
}

func TestValidator_RegexShorthandIsEnforcedNotFailOpen(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})

    requireValidationErrors(t, validatorInstance.Validate(testValidationRuntime(), payloadWithRegexShorthand{Value: "does-not-match"}, ValidateOptions{}))
    requireNoValidationErrors(t, validatorInstance.Validate(testValidationRuntime(), payloadWithRegexShorthand{Value: "abc"}, ValidateOptions{}))
}

func TestValidator_RegexShorthandWithCommaMatchesParenthesizedForm(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})

    requireNoValidationErrors(t, validatorInstance.Validate(testValidationRuntime(), payloadWithRegexShorthandCommaInCharClass{Value: "a"}, ValidateOptions{}))
    requireNoValidationErrors(t, validatorInstance.Validate(testValidationRuntime(), payloadWithRegexShorthandCommaInCharClass{Value: "b"}, ValidateOptions{}))
    requireValidationErrors(t, validatorInstance.Validate(testValidationRuntime(), payloadWithRegexShorthandCommaInCharClass{Value: "z"}, ValidateOptions{}))

    requireNoValidationErrors(t, validatorInstance.Validate(testValidationRuntime(), payloadWithRegexShorthandCommaInQuantifier{Value: "aa"}, ValidateOptions{}))
    requireValidationErrors(t, validatorInstance.Validate(testValidationRuntime(), payloadWithRegexShorthandCommaInQuantifier{Value: "aaa"}, ValidateOptions{}))
}

func TestValidator_CustomConstraint(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})
    validatorInstance.RegisterConstraint("my_custom", &customConstraint{})

    payload := customPayload{
        Code: "XYZ",
    }

    err := validatorInstance.Validate(testValidationRuntime(), payload, ValidateOptions{})
    validationErrors := requireValidationErrors(t, err)

    validationError, ok := validationErrors[0].(*ValidationError)
    if false == ok {
        t.Fatalf("expected *ValidationError")
    }

    if "Code" != validationError.Field() && "code" != validationError.Field() {
        t.Fatalf("expected field to be set by validator")
    }

    payload.Code = "ABC"
    err = validatorInstance.Validate(testValidationRuntime(), payload, ValidateOptions{})
    requireNoValidationErrors(t, err)
}

func TestValidator_RegisterConstraint_PanicsOnDuplicateName(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})
    validatorInstance.RegisterConstraint("my_custom", &customConstraint{})

    defer func() {
        if nil == recover() {
            t.Fatalf("expected panic")
        }
    }()

    validatorInstance.RegisterConstraint("my_custom", &customConstraint{})
}

func TestValidator_ReturnsUnknownRuleError(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})

    err := validatorInstance.Validate(testValidationRuntime(), payloadWithUnknownRule{Name: "x"}, ValidateOptions{})
    validationErrors := requireValidationErrors(t, err)

    validationError, ok := validationErrors[0].(*ValidationError)
    if false == ok {
        t.Fatalf("expected *ValidationError")
    }

    if ErrorUnknownRule != validationError.Code() {
        t.Fatalf("unexpected code %q", validationError.Code())
    }
}

func TestValidator_MalformedNumericParameterFailsClosed(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})

    for _, payload := range []any{
        payloadWithMalformedGreaterThan{Quantity: 5},
        payloadWithMalformedMinLength{Name: "anything"},
    } {
        validationErrors := requireValidationErrors(t, validatorInstance.Validate(testValidationRuntime(), payload, ValidateOptions{}))

        validationError, ok := validationErrors[0].(*ValidationError)
        if false == ok {
            t.Fatalf("expected *ValidationError, got %T", validationErrors[0])
        }

        if ErrorInvalidRuleSyntax != validationError.Code() {
            t.Fatalf("expected a malformed numeric parameter to fail closed with code %q, got %q", ErrorInvalidRuleSyntax, validationError.Code())
        }

        if nil == validationError.Context()["parameters"] {
            t.Fatalf("expected the refused rule's parameters under parameters, got %v", validationError.Context())
        }
    }

    fractionalErrors := requireValidationErrors(t, validatorInstance.Validate(testValidationRuntime(), payloadWithFractionalMaxLength{Name: "abc"}, ValidateOptions{}))

    fractionalError, ok := fractionalErrors[0].(*ValidationError)
    if false == ok {
        t.Fatalf("expected *ValidationError, got %T", fractionalErrors[0])
    }

    if ErrorInvalidRuleSyntax != fractionalError.Code() {
        t.Fatalf("expected a fractional bound to fail closed with code %q, got %q", ErrorInvalidRuleSyntax, fractionalError.Code())
    }
}

type payloadWithGreaterThanUnknownParam struct {
    Count int `json:"count" validate:"greaterThan(min=18)"`
}

type payloadWithLessThanUnknownParam struct {
    Count int `json:"count" validate:"lessThan(max=5)"`
}

type payloadWithMinLengthUnknownParam struct {
    Name string `json:"name" validate:"min(len=8)"`
}

type payloadWithMaxLengthUnknownParam struct {
    Name string `json:"name" validate:"max(limit=10)"`
}

type payloadWithRegexUnknownParam struct {
    Value string `json:"value" validate:"regex(re=^[0-9]{4}$)"`
}

type payloadWithGreaterThanShorthand struct {
    Count int `json:"count" validate:"greaterThan=5"`
}

func TestValidator_UnrecognizedParameterKeyFailsClosed(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})

    for _, payload := range []any{
        payloadWithGreaterThanUnknownParam{Count: -1},
        payloadWithLessThanUnknownParam{Count: 100},
        payloadWithMinLengthUnknownParam{Name: ""},
        payloadWithMaxLengthUnknownParam{Name: "value"},
        payloadWithRegexUnknownParam{Value: "not-four-digits"},
    } {
        validationErrors := requireValidationErrors(t, validatorInstance.Validate(testValidationRuntime(), payload, ValidateOptions{}))

        validationError, ok := validationErrors[0].(*ValidationError)
        if false == ok {
            t.Fatalf("expected *ValidationError, got %T", validationErrors[0])
        }

        if ErrorInvalidRuleSyntax != validationError.Code() {
            t.Fatalf("expected an unrecognized constraint parameter to fail closed with code %q, got %q", ErrorInvalidRuleSyntax, validationError.Code())
        }
    }

    requireValidationErrors(t, validatorInstance.Validate(testValidationRuntime(), payloadWithGreaterThanShorthand{Count: 3}, ValidateOptions{}))
    requireNoValidationErrors(t, validatorInstance.Validate(testValidationRuntime(), payloadWithGreaterThanShorthand{Count: 9}, ValidateOptions{}))
}

func TestValidator_MapsJsonTagNameAsField(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})

    err := validatorInstance.Validate(testValidationRuntime(), payloadWithJsonName{Value: ""}, ValidateOptions{})
    validationErrors := requireValidationErrors(t, err)

    validationError, ok := validationErrors[0].(*ValidationError)
    if false == ok {
        t.Fatalf("expected *ValidationError")
    }

    if "my_value" != validationError.Field() {
        t.Fatalf("expected json field name")
    }
}

func TestValidator_SkipsUnexportedFields(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})

    err := validatorInstance.Validate(testValidationRuntime(), payloadWithPrivateField{
        value: "",
        Name:  "",
    }, ValidateOptions{})
    validationErrors := requireValidationErrors(t, err)

    if 1 != len(validationErrors) {
        t.Fatalf("expected 1 error")
    }
}

func TestValidator_IgnoresValidateDashTag(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})

    err := validatorInstance.Validate(testValidationRuntime(), payloadWithIgnoredTag{Name: ""}, ValidateOptions{})
    requireNoValidationErrors(t, err)
}

func TestValidator_Validate_ReturnsEmptyWhenNilInput(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})

    err := validatorInstance.Validate(testValidationRuntime(), nil, ValidateOptions{})
    requireNoValidationErrors(t, err)
}

func TestValidator_Validate_ReturnsEmptyWhenNonStruct(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})

    err := validatorInstance.Validate(testValidationRuntime(), "x", ValidateOptions{})
    requireNoValidationErrors(t, err)
}

func TestValidator_Validate_WorksWithPointerToStruct(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})

    payload := &testPayload{}

    err := validatorInstance.Validate(testValidationRuntime(), payload, ValidateOptions{})
    _ = requireValidationErrors(t, err)
}

func TestValidator_Validate_TypedNilPointer_ReturnsEmptyWithoutPanic(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})

    defer func() {
        if nil != recover() {
            t.Fatalf("did not expect panic")
        }
    }()

    var payload *testPayload = nil

    err := validatorInstance.Validate(testValidationRuntime(), payload, ValidateOptions{})
    requireNoValidationErrors(t, err)
}

func TestValidator_RegexConstraint_WithPatternParameter(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})

    err := validatorInstance.Validate(testValidationRuntime(), payloadWithRegex{Value: "zzz"}, ValidateOptions{})
    _ = requireValidationErrors(t, err)

    err = validatorInstance.Validate(testValidationRuntime(), payloadWithRegex{Value: "abc"}, ValidateOptions{})
    requireNoValidationErrors(t, err)
}

func TestValidator_RegexConstraint_AllowsCommaInsideCharClass(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})

    err := validatorInstance.Validate(testValidationRuntime(), payloadWithRegexCommaInCharClass{Value: "z"}, ValidateOptions{})
    _ = requireValidationErrors(t, err)

    err = validatorInstance.Validate(testValidationRuntime(), payloadWithRegexCommaInCharClass{Value: "a"}, ValidateOptions{})
    requireNoValidationErrors(t, err)
}

func TestValidator_RegexConstraint_AllowsCommaInsideQuantifier(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})

    err := validatorInstance.Validate(testValidationRuntime(), payloadWithRegexCommaInQuantifier{Value: "aaa"}, ValidateOptions{})
    _ = requireValidationErrors(t, err)

    err = validatorInstance.Validate(testValidationRuntime(), payloadWithRegexCommaInQuantifier{Value: "a"}, ValidateOptions{})
    requireNoValidationErrors(t, err)

    err = validatorInstance.Validate(testValidationRuntime(), payloadWithRegexCommaInQuantifier{Value: "aa"}, ValidateOptions{})
    requireNoValidationErrors(t, err)
}

type payloadWithGreaterThan struct {
    Age int `json:"age" validate:"greaterThan=0"`
}

type payloadWithGreaterThanFloat struct {
    Price float64 `json:"price" validate:"greaterThan=0"`
}

func TestValidator_GreaterThanConstraint_PassesForPositiveValue(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})

    err := validatorInstance.Validate(testValidationRuntime(), payloadWithGreaterThan{Age: 25}, ValidateOptions{})
    requireNoValidationErrors(t, err)
}

func TestValidator_GreaterThanConstraint_FailsForZero(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})

    err := validatorInstance.Validate(testValidationRuntime(), payloadWithGreaterThan{Age: 0}, ValidateOptions{})
    _ = requireValidationErrors(t, err)
}

func TestValidator_GreaterThanConstraint_FailsForNegativeValue(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})

    err := validatorInstance.Validate(testValidationRuntime(), payloadWithGreaterThan{Age: -5}, ValidateOptions{})
    _ = requireValidationErrors(t, err)
}

func TestValidator_GreaterThanConstraint_Float64PassesForPositiveValue(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})

    err := validatorInstance.Validate(testValidationRuntime(), payloadWithGreaterThanFloat{Price: 0.01}, ValidateOptions{})
    requireNoValidationErrors(t, err)
}

func TestValidator_GreaterThanConstraint_Float64FailsForZero(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})

    err := validatorInstance.Validate(testValidationRuntime(), payloadWithGreaterThanFloat{Price: 0.0}, ValidateOptions{})
    _ = requireValidationErrors(t, err)
}

func TestValidator_Validate_ReturnsInvalidRuleSyntaxErrorForInvalidTag(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})

    err := validatorInstance.Validate(testValidationRuntime(), payloadWithInvalidTag{Name: "x"}, ValidateOptions{})
    validationErrors := requireValidationErrors(t, err)

    validationError, ok := validationErrors[0].(*ValidationError)
    if false == ok {
        t.Fatalf("expected *ValidationError")
    }

    if ErrorInvalidRuleSyntax != validationError.Code() {
        t.Fatalf("expected code `%s`, got `%s`", ErrorInvalidRuleSyntax, validationError.Code())
    }
}

type betweenLengthConstraint struct {
    min int
    max int
}

func (instance *betweenLengthConstraint) Validate(validationContext validationcontract.ValidationContext, value any) validationcontract.ValidationError {
    resolved, ok := dereferenceValue(value)
    if false == ok {
        return nil
    }

    stringValue := fmt.Sprintf("%v", resolved)
    if len(stringValue) < instance.min || len(stringValue) > instance.max {
        return NewValidationError(validationContext.Field, "length out of bounds", "betweenLength", nil)
    }

    return nil
}

func (instance *betweenLengthConstraint) WithParameters(parameters map[string]string) (validationcontract.Constraint, error) {
    configured := &betweenLengthConstraint{min: instance.min, max: instance.max}

    if valueString, exists := parameters["min"]; true == exists {
        parsed, ok := parseIntStrict(valueString)
        if false == ok {
            return nil, exception.NewError("invalid between min parameter", nil, nil)
        }
        configured.min = parsed
    }

    if valueString, exists := parameters["max"]; true == exists {
        parsed, ok := parseIntStrict(valueString)
        if false == ok {
            return nil, exception.NewError("invalid between max parameter", nil, nil)
        }
        configured.max = parsed
    }

    return configured, nil
}

type rigidConstraint struct{}

func (instance *rigidConstraint) Validate(validationContext validationcontract.ValidationContext, value any) validationcontract.ValidationError {
    return nil
}

type payloadWithBetween struct {
    Code string `json:"code" validate:"betweenLength(min=2,max=3)"`
}

type payloadWithRigidParameters struct {
    Code string `json:"code" validate:"rigid(strictness=high)"`
}

func TestValidator_CustomParameterizedConstraintConsumesParameters(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})
    validatorInstance.RegisterConstraint("betweenLength", &betweenLengthConstraint{min: 0, max: 1000})

    tooShort := payloadWithBetween{Code: "a"}
    err := validatorInstance.Validate(testValidationRuntime(), tooShort, ValidateOptions{})
    requireValidationErrors(t, err)

    inBounds := payloadWithBetween{Code: "ab"}
    err = validatorInstance.Validate(testValidationRuntime(), inBounds, ValidateOptions{})
    requireNoValidationErrors(t, err)

    tooLong := payloadWithBetween{Code: "abcd"}
    err = validatorInstance.Validate(testValidationRuntime(), tooLong, ValidateOptions{})
    requireValidationErrors(t, err)
}

func TestValidator_ParametersOnNonParameterizableConstraintFailClosed(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})
    validatorInstance.RegisterConstraint("rigid", &rigidConstraint{})

    err := validatorInstance.Validate(testValidationRuntime(), payloadWithRigidParameters{Code: "anything"}, ValidateOptions{})
    validationErrors := requireValidationErrors(t, err)

    validationError, ok := validationErrors[0].(*ValidationError)
    if false == ok {
        t.Fatalf("expected *ValidationError")
    }

    if ErrorInvalidRuleSyntax != validationError.Code() {
        t.Fatalf("expected the invalid-rule code, got %q", validationError.Code())
    }
}

func TestValidator_ParametersOnNonParameterizableBuiltInFailClosed(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})

    type payloadWithParameterizedEmail struct {
        Email string `json:"email" validate:"email(strict=yes)"`
    }

    err := validatorInstance.Validate(testValidationRuntime(), payloadWithParameterizedEmail{Email: "valid@example.com"}, ValidateOptions{})
    requireValidationErrors(t, err)
}

type nestedItem struct {
    Sku string `json:"sku" validate:"notBlank,regex=^[A-Z0-9]{8}$"`
}

type nestedOrder struct {
    Items []nestedItem `json:"items" validate:"notEmpty"`
    Bill  nestedItem   `json:"bill"`
}

type cyclicNode struct {
    Name string      `json:"name" validate:"notBlank"`
    Next *cyclicNode `json:"next"`
}

func findValidationErrorByField(validationErrors ValidationErrors, field string) validationcontract.ValidationError {
    for _, candidate := range validationErrors {
        if field == candidate.Field() {
            return candidate
        }
    }

    return nil
}

func TestValidator_EnforcesNestedConstraints(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})

    payload := nestedOrder{
        Items: []nestedItem{{Sku: ""}},
        Bill:  nestedItem{Sku: "###"},
    }

    err := validatorInstance.Validate(testValidationRuntime(), payload, ValidateOptions{})
    validationErrors := requireValidationErrors(t, err)

    if nil == findValidationErrorByField(validationErrors, "items[0].sku") {
        t.Fatalf("expected an error on items[0].sku, got: %s", validationErrors.Error())
    }

    if nil == findValidationErrorByField(validationErrors, "bill.sku") {
        t.Fatalf("expected an error on bill.sku, got: %s", validationErrors.Error())
    }
}

func TestValidator_AcceptsValidNestedPayload(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})

    payload := nestedOrder{
        Items: []nestedItem{{Sku: "ABCD1234"}},
        Bill:  nestedItem{Sku: "ZZZZ9999"},
    }

    err := validatorInstance.Validate(testValidationRuntime(), payload, ValidateOptions{})
    requireNoValidationErrors(t, err)
}

func TestValidator_CyclicPayloadTerminates(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})

    node := &cyclicNode{Name: "root"}
    node.Next = node

    err := validatorInstance.Validate(testValidationRuntime(), node, ValidateOptions{})
    requireNoValidationErrors(t, err)
}

func TestValidateStruct_SkipsAFieldJsonNeverPopulates(t *testing.T) {
    type payload struct {
        Internal string `json:"-" validate:"notBlank"`
        Name     string `json:"name"`
    }

    validator := NewValidator(ValidatorConfig{})

    validateErr := validator.Validate(testValidationRuntime(), &payload{Name: "ok"}, ValidateOptions{})
    if nil != validateErr {
        t.Fatalf("expected the json:\"-\" field to be skipped, got %v", validateErr)
    }
}

type shadowedStamp struct {
    UpdatedBy string `json:"updatedBy" validate:"notBlank"`
}

type shadowingPayload struct {
    shadowedStamp
    UpdatedBy string `json:"updatedBy"`
}

func TestValidateStruct_SkipsAPromotedFieldShadowedByTheOuterOne(t *testing.T) {
    validator := NewValidator(ValidatorConfig{})

    validateErr := validator.Validate(testValidationRuntime(), &shadowingPayload{UpdatedBy: ""}, ValidateOptions{})
    if nil != validateErr {
        t.Fatalf("expected the shadowed promoted field to be skipped, got %v", validateErr)
    }
}

type ambiguousLeft struct {
    Origin string `validate:"notBlank"`
}

type ambiguousRight struct {
    Origin string `validate:"notBlank"`
}

type ambiguousPayload struct {
    ambiguousLeft
    ambiguousRight
}

func TestValidateStruct_DropsAnAmbiguousPromotedName(t *testing.T) {
    validator := NewValidator(ValidatorConfig{})

    validateErr := validator.Validate(testValidationRuntime(), &ambiguousPayload{}, ValidateOptions{})
    if nil != validateErr {
        t.Fatalf("expected the ambiguous name to be dropped, got %v", validateErr)
    }
}

type taggedTwin struct {
    Source string `json:"Origin" validate:"notBlank"`
}

type untaggedTwin struct {
    Origin string `validate:"notBlank"`
}

type taggedWinsPayload struct {
    taggedTwin
    untaggedTwin
}

func TestValidateStruct_TaggedPromotedFieldBeatsTheUntaggedTwin(t *testing.T) {
    validator := NewValidator(ValidatorConfig{})

    validateErr := validator.Validate(testValidationRuntime(), &taggedWinsPayload{
        taggedTwin: taggedTwin{Source: "set"},
    }, ValidateOptions{})
    if nil != validateErr {
        t.Fatalf("expected only the tagged twin to be validated, got %v", validateErr)
    }

    failingErr := validator.Validate(testValidationRuntime(), &taggedWinsPayload{}, ValidateOptions{})
    if nil == failingErr {
        t.Fatalf("expected the tagged twin's tag to still run")
    }
}

type StackedDiamondLeaf struct {
    CreatedBy string `validate:"notBlank"`
}

type StackedDiamondMiddle struct {
    StackedDiamondLeaf
}

type StackedDiamondFirstBranch struct {
    StackedDiamondMiddle
}

type StackedDiamondSecondBranch struct {
    StackedDiamondMiddle
}

type StackedDiamondPayload struct {
    StackedDiamondFirstBranch
    StackedDiamondSecondBranch
    Title string `json:"title" validate:"notBlank"`
}

func TestValidateStruct_AStackedDiamondKeepsThePopulatedNameValidated(t *testing.T) {
    decoded := StackedDiamondPayload{}

    if unmarshalErr := json.Unmarshal([]byte(`{"CreatedBy":"filled"}`), &decoded); nil != unmarshalErr {
        t.Fatalf("unexpected error: %v", unmarshalErr)
    }

    if "filled" != decoded.StackedDiamondFirstBranch.StackedDiamondMiddle.StackedDiamondLeaf.CreatedBy {
        t.Fatalf(
            "expected encoding/json to populate the name promoted past the diamond, got %q",
            decoded.StackedDiamondFirstBranch.StackedDiamondMiddle.StackedDiamondLeaf.CreatedBy,
        )
    }

    validator := NewValidator(ValidatorConfig{})

    validationErrors := requireValidationErrors(t, validator.Validate(testValidationRuntime(), &StackedDiamondPayload{Title: "set"}, ValidateOptions{}))

    for _, candidate := range validationErrors {
        if "CreatedBy" == candidate.Field() {
            return
        }
    }

    t.Fatalf("expected the diamond-promoted CreatedBy to be validated, got %v", validationErrors)
}

func TestValidateStruct_ValidatesFieldsPromotedThroughAnUnexportedEmbed(t *testing.T) {
    validator := NewValidator(ValidatorConfig{})

    validateErr := validator.Validate(testValidationRuntime(), &struct {
        shadowedStamp
        Name string `json:"name"`
    }{}, ValidateOptions{})
    if nil == validateErr {
        t.Fatalf("expected the promoted notBlank to run against the empty field")
    }
}

type nilEmbedPayload struct {
    *shadowedStamp
    Name string `json:"name"`
}

type valueEmbedPayload struct {
    shadowedStamp
    Name string `json:"name"`
}

func TestValidateStruct_ValidatesANilPointerEmbedAsAValueEmbed(t *testing.T) {
    validator := NewValidator(ValidatorConfig{})

    pointerErrors := requireValidationErrors(t, validator.Validate(testValidationRuntime(), &nilEmbedPayload{Name: "ok"}, ValidateOptions{}))
    valueErrors := requireValidationErrors(t, validator.Validate(testValidationRuntime(), &valueEmbedPayload{Name: "ok"}, ValidateOptions{}))

    if pointerErrors.Error() != valueErrors.Error() {
        t.Fatalf(
            "expected a nil pointer embed to validate exactly as a value embed, got %q against %q",
            pointerErrors.Error(),
            valueErrors.Error(),
        )
    }

    if "updatedBy: this field is required" != pointerErrors.Error() {
        t.Fatalf("expected the promoted notBlank to run against the zero value, got %q", pointerErrors.Error())
    }
}

type nilEmbedShadowedStamp struct {
    UpdatedBy string `json:"updatedBy" validate:"notBlank"`
    Reason    string `json:"reason" validate:"notBlank"`
}

type nilEmbedShadowingPayload struct {
    *nilEmbedShadowedStamp
    UpdatedBy string `json:"updatedBy"`
}

func TestValidateStruct_NilPointerEmbedKeepsItsPlaceInTheDominance(t *testing.T) {
    validator := NewValidator(ValidatorConfig{})

    validationErrors := requireValidationErrors(t, validator.Validate(testValidationRuntime(), &nilEmbedShadowingPayload{}, ValidateOptions{}))

    if "reason: this field is required" != validationErrors.Error() {
        t.Fatalf(
            "expected the shadowed promoted field to stay out and the unshadowed one to be reported, got %q",
            validationErrors.Error(),
        )
    }
}

type TaggedEmbed struct {
    Name string `json:"embedName"`
}

type taggedEmbedPayload struct {
    TaggedEmbed `validate:"notEmpty"`
    Title       string `json:"title"`
}

func TestValidateStruct_AppliesTheTagDeclaredOnAPromotedEmbed(t *testing.T) {
    validator := NewValidator(ValidatorConfig{})

    validateErr := validator.Validate(testValidationRuntime(), &taggedEmbedPayload{}, ValidateOptions{})
    if nil == validateErr {
        t.Fatalf("expected the embed's own tag to run")
    }
}

type payloadWithPaddedSkipTag struct {
    Anything string `validate:" - "`
}

func TestValidator_PaddedDashSkipsValidation(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})

    requireNoValidationErrors(t, validatorInstance.Validate(testValidationRuntime(), payloadWithPaddedSkipTag{Anything: "x"}, ValidateOptions{}))
    requireNoValidationErrors(t, validatorInstance.Validate(testValidationRuntime(), payloadWithPaddedSkipTag{}, ValidateOptions{}))
}

type payloadWithValueLessGreaterThan struct {
    Count int `json:"count" validate:"greaterThan"`
}

func TestValidator_ValueLessParameterizedRuleFailsClosed(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})

    for _, count := range []int{0, 1} {
        validationErrors := requireValidationErrors(t, validatorInstance.Validate(testValidationRuntime(), payloadWithValueLessGreaterThan{Count: count}, ValidateOptions{}))

        validationError, ok := validationErrors[0].(*ValidationError)
        if false == ok {
            t.Fatalf("expected *ValidationError, got %T", validationErrors[0])
        }

        if ErrorInvalidRuleSyntax != validationError.Code() {
            t.Fatalf("expected a value-less parameterized rule to fail closed with code %q, got %q", ErrorInvalidRuleSyntax, validationError.Code())
        }
    }
}

type deepValidationNode struct {
    Name  string              `json:"name" validate:"notBlank"`
    Child *deepValidationNode `json:"child"`
}

func buildDeepValidationChain(levels int, deepestName string) *deepValidationNode {
    root := &deepValidationNode{Name: "node"}

    current := root
    for level := 2; level <= levels; level++ {
        current.Child = &deepValidationNode{Name: "node"}
        current = current.Child
    }

    current.Name = deepestName

    return root
}

func TestValidateStruct_EnforcesConstraintsAtTheDeepestAllowedNestingLevel(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})

    requireValidationErrors(t, validatorInstance.Validate(testValidationRuntime(), buildDeepValidationChain(65, ""), ValidateOptions{}))
    requireNoValidationErrors(t, validatorInstance.Validate(testValidationRuntime(), buildDeepValidationChain(65, "leaf"), ValidateOptions{}))
}

func TestValidateStruct_FailsClosedPastTheNestingDepthLimit(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})

    validationErrors := requireValidationErrors(t, validatorInstance.Validate(testValidationRuntime(), buildDeepValidationChain(66, ""), ValidateOptions{}))

    for _, validationError := range validationErrors {
        if ErrorNestingDepthExceeded == validationError.Code() {
            return
        }
    }

    t.Fatalf("expected a nesting-depth error past the limit, got %q", validationErrors.Error())
}

type countingConstraint struct {
    withParametersCount int
}

func (instance *countingConstraint) Validate(validationContext validationcontract.ValidationContext, value any) validationcontract.ValidationError {
    return nil
}

func (instance *countingConstraint) WithParameters(parameters map[string]string) (validationcontract.Constraint, error) {
    instance.withParametersCount++

    return &countingConstraint{}, nil
}

type memoizedConstraintElement struct {
    Value string `json:"value" validate:"counting(mode=strict)"`
}

type memoizedConstraintPayload struct {
    Values []memoizedConstraintElement `json:"values"`
}

func TestValidator_ConstructsAParameterizedConstraintOncePerTag(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})

    counting := &countingConstraint{}
    validatorInstance.RegisterConstraint("counting", counting)

    requireNoValidationErrors(
        t,
        validatorInstance.Validate(testValidationRuntime(), memoizedConstraintPayload{
            Values: make([]memoizedConstraintElement, 64),
        }, ValidateOptions{}),
    )

    if 1 != counting.withParametersCount {
        t.Fatalf("expected the constraint to be constructed once, got %d constructions", counting.withParametersCount)
    }
}

func TestValidator_ConstraintCacheKeyDistinguishesEquivalentLookingParameters(t *testing.T) {
    first := constraintCacheKey("min", map[string]string{"a": "b=c"})
    second := constraintCacheKey("min", map[string]string{"a=b": "c"})

    if first == second {
        t.Fatalf("expected distinct cache keys, both were %q", first)
    }

    third := constraintCacheKey("min", map[string]string{"value": "2", "mode": "strict"})
    fourth := constraintCacheKey("min", map[string]string{"mode": "strict", "value": "2"})

    if third != fourth {
        t.Fatalf("expected the same key regardless of map order, got %q and %q", third, fourth)
    }
}

type concurrentValidationElement struct {
    Code string `json:"code" validate:"regex(pattern=^[a-z]+$),min(value=2),concurrentCounting(mode=strict)"`
}

type concurrentValidationPayload struct {
    Values []concurrentValidationElement `json:"values"`
}

type concurrentCountingConstraint struct {
    constructionCount atomic.Int64
}

func (instance *concurrentCountingConstraint) Validate(validationContext validationcontract.ValidationContext, value any) validationcontract.ValidationError {
    return nil
}

func (instance *concurrentCountingConstraint) WithParameters(parameters map[string]string) (validationcontract.Constraint, error) {
    instance.constructionCount.Add(1)

    return &concurrentCountingConstraint{}, nil
}

func TestValidator_ValidatesConcurrentlyWithMemoizedConstraints(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})

    counting := &concurrentCountingConstraint{}
    validatorInstance.RegisterConstraint("concurrentCounting", counting)

    payload := concurrentValidationPayload{
        Values: make([]concurrentValidationElement, 32),
    }
    for index := range payload.Values {
        payload.Values[index].Code = "abc"
    }

    const workerCount = 8
    const iterationCount = 32
    resolved := make([]validationcontract.Constraint, workerCount)

    waitGroup := sync.WaitGroup{}

    for worker := 0; worker < workerCount; worker++ {
        waitGroup.Add(1)

        go func(slot int) {
            defer waitGroup.Done()

            for iteration := 0; iteration < iterationCount; iteration++ {
                if validateErr := validatorInstance.Validate(testValidationRuntime(), payload, ValidateOptions{}); nil != validateErr {
                    t.Errorf("unexpected validation error: %v", validateErr)

                    return
                }

                constraint, ok, _ := validatorInstance.createConstraintWithParameters("concurrentCounting", map[string]string{"mode": "strict"})
                if false == ok {
                    t.Errorf("expected the parameterized constraint to resolve")

                    return
                }

                resolved[slot] = constraint
            }
        }(worker)
    }

    waitGroup.Wait()

    constructionCount := counting.constructionCount.Load()
    if constructionCount < 1 || int64(workerCount) < constructionCount {
        t.Fatalf("expected at most one construction per goroutine, got %d", constructionCount)
    }

    if int64(workerCount*iterationCount) <= constructionCount {
        t.Fatalf("expected the memo to keep constructions far below the validated values, got %d", constructionCount)
    }

    for slot := 1; slot < workerCount; slot++ {
        if resolved[0] != resolved[slot] {
            t.Fatalf("expected every goroutine to share one constraint instance, worker %d resolved a different one", slot)
        }
    }
}

type selfEmbeddingPayload struct {
    *selfEmbeddingPayload
    Label string `json:"label" validate:"notBlank"`
}

type mutuallyEmbeddingLeft struct {
    *mutuallyEmbeddingRight
    Left string `json:"left" validate:"notBlank"`
}

type mutuallyEmbeddingRight struct {
    *mutuallyEmbeddingLeft
    Right string `json:"right" validate:"notBlank"`
}

func TestValidateStruct_TerminatesOnASelfReferentialNilPointerEmbed(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})

    selfErrors := requireValidationErrors(t, validatorInstance.Validate(testValidationRuntime(), &selfEmbeddingPayload{}, ValidateOptions{}))
    if "label: this field is required" != selfErrors.Error() {
        t.Fatalf("expected the self-embedded field to be reported exactly once, got %q", selfErrors.Error())
    }

    mutualErrors := requireValidationErrors(t, validatorInstance.Validate(testValidationRuntime(), &mutuallyEmbeddingLeft{}, ValidateOptions{}))
    if "left: this field is required; right: this field is required" != mutualErrors.Error() {
        t.Fatalf("expected both sides of the cycle to be walked exactly once, got %q", mutualErrors.Error())
    }
}

type freeFormPayload struct {
    Name     string         `json:"name" validate:"notBlank"`
    Metadata map[string]any `json:"metadata"`
}

func buildFreeFormNesting(levels int) map[string]any {
    deepest := map[string]any{"leaf": "value"}

    current := deepest
    for level := 1; level < levels; level++ {
        current = map[string]any{"k": current}
    }

    return current
}

type depthCutSliceNode struct {
    Name     string              `json:"name" validate:"notBlank"`
    Children []depthCutSliceNode `json:"children"`
}

type depthCutMapNode struct {
    Name     string                     `json:"name" validate:"notBlank"`
    Children map[string]depthCutMapNode `json:"children"`
}

func TestValidateStruct_FailsClosedPastTheNestingDepthLimitThroughCollections(t *testing.T) {
    sliceNode := depthCutSliceNode{Name: "leaf"}
    mapNode := depthCutMapNode{Name: "leaf"}

    for level := 0; level < 60; level++ {
        sliceNode = depthCutSliceNode{Name: "node", Children: []depthCutSliceNode{sliceNode}}
        mapNode = depthCutMapNode{Name: "node", Children: map[string]depthCutMapNode{"child": mapNode}}
    }

    validatorInstance := NewValidator(ValidatorConfig{})

    requireValidationErrors(t, validatorInstance.Validate(testValidationRuntime(), sliceNode, ValidateOptions{}))
    requireValidationErrors(t, validatorInstance.Validate(testValidationRuntime(), mapNode, ValidateOptions{}))
}

func TestValidator_FreeFormMapPayloadIsNotRejectedUpToTheNestingDepthLimit(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})

    for _, levels := range []int{1, 8, 63, 64} {
        errs := validatorInstance.Validate(testValidationRuntime(), freeFormPayload{Name: "given", Metadata: buildFreeFormNesting(levels)}, ValidateOptions{})
        if nil != errs {
            t.Fatalf("expected %d levels of tag-free json to validate, got %v", levels, errs)
        }
    }

    for _, levels := range []int{65, 80, 160} {
        validationErrors := requireValidationErrors(
            t,
            validatorInstance.Validate(testValidationRuntime(), freeFormPayload{Name: "given", Metadata: buildFreeFormNesting(levels)}, ValidateOptions{}),
        )

        if ErrorNestingDepthExceeded != validationErrors[0].Code() {
            t.Fatalf("expected %d levels to be reported at the cut, got %q", levels, validationErrors.Error())
        }
    }
}

type promotedTimeCodecPayload struct {
    time.Time
    Name string `json:"name" validate:"notBlank"`
}

type ordinaryTimeFieldPayload struct {
    CreatedAt time.Time `json:"createdAt"`
    Name      string    `json:"name" validate:"notBlank"`
}

func TestValidateStruct_PromotedTimeCodecLeavesNoSiblingToValidate(t *testing.T) {
    payload := promotedTimeCodecPayload{}

    if unmarshalErr := json.Unmarshal([]byte(`"2026-01-01T00:00:00Z"`), &payload); nil != unmarshalErr {
        t.Fatalf("unexpected error: %v", unmarshalErr)
    }

    if "2026-01-01T00:00:00Z" != payload.Time.Format(time.RFC3339) {
        t.Fatalf("expected the promoted codec to own the decode, got %v", payload.Time)
    }

    if "" != payload.Name {
        t.Fatalf("expected the sibling to stay unpopulated, got %q", payload.Name)
    }

    validatorInstance := NewValidator(ValidatorConfig{})

    requireNoValidationErrors(t, validatorInstance.Validate(testValidationRuntime(), payload, ValidateOptions{}))

    encoded, marshalErr := json.Marshal(payload)
    if nil != marshalErr {
        t.Fatalf("unexpected error: %v", marshalErr)
    }

    if `"2026-01-01T00:00:00Z"` != string(encoded) {
        t.Fatalf("expected the promoted codec to own the wire form, got %s", encoded)
    }
}

func TestValidateStruct_OrdinaryTimeFieldKeepsItsSiblingsValidated(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})

    errs := requireValidationErrors(t, validatorInstance.Validate(testValidationRuntime(), ordinaryTimeFieldPayload{}, ValidateOptions{}))
    if "name: this field is required" != errs.Error() {
        t.Fatalf("expected the sibling constraint to be enforced, got %q", errs.Error())
    }
}

func TestIsPromotedValidationEmbed_FlattensATimeEmbedLikeEveryOtherEmbed(t *testing.T) {
    field, found := reflect.TypeOf(promotedTimeCodecPayload{}).FieldByName("Time")
    if false == found {
        t.Fatalf("expected the embedded time field to be reachable")
    }

    if false == isPromotedValidationEmbed(field) {
        t.Fatalf("expected an untagged time.Time embed to flatten like every other embed")
    }
}

type nilLeafDepthLeaf struct {
    Name string `json:"name" validate:"notBlank"`
}

type nilLeafDepthWrapper struct {
    Inner *nilLeafDepthWrapper `json:"inner"`
    Leaf  *nilLeafDepthLeaf    `json:"leaf"`
}

func buildNilLeafDepthChain(levels int) nilLeafDepthWrapper {
    outermost := &nilLeafDepthWrapper{}

    for level := 1; level < levels; level++ {
        outermost = &nilLeafDepthWrapper{Inner: outermost}
    }

    return *outermost
}

func TestValidateStruct_DepthCutIgnoresANilMemberPastTheLimit(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})

    requireNoValidationErrors(t, validatorInstance.Validate(testValidationRuntime(), buildNilLeafDepthChain(33), ValidateOptions{}))
}

type taglessDepthNode struct {
    Child *taglessDepthNode `json:"child"`
    Name  string            `json:"name"`
}

func buildTaglessDepthChain(levels int) *taglessDepthNode {
    root := &taglessDepthNode{Name: "node"}

    current := root
    for level := 2; level <= levels; level++ {
        current.Child = &taglessDepthNode{Name: "node"}
        current = current.Child
    }

    return root
}

func TestValidateStruct_TaglessChainPastTheNestingDepthLimitIsAccepted(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})

    for _, levels := range []int{66, 80, 160} {
        errs := validatorInstance.Validate(testValidationRuntime(), buildTaglessDepthChain(levels), ValidateOptions{})
        if nil != errs {
            t.Fatalf("expected %d tag-free levels to validate, got %v", levels, errs)
        }
    }
}

func TestValidateStruct_DepthCutReportsOnlyTheTruncatedSubtree(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{MaxRenderedPathLength: bound.Of(1024)})

    validationErrors := requireValidationErrors(t, validatorInstance.Validate(testValidationRuntime(), buildDeepValidationChain(66, ""), ValidateOptions{}))

    if 1 != len(validationErrors) {
        t.Fatalf("expected exactly one error at the cut, got %q", validationErrors.Error())
    }

    if ErrorNestingDepthExceeded != validationErrors[0].Code() {
        t.Fatalf("expected the nesting-depth code, got %q", validationErrors[0].Code())
    }

    expectedPath := "child"
    for level := 3; level <= 66; level++ {
        expectedPath = expectedPath + ".child"
    }

    if expectedPath != validationErrors[0].Field() {
        t.Fatalf("expected the cut to name the truncated member %q, got %q", expectedPath, validationErrors[0].Field())
    }
}

type interfaceMemberLeaf struct {
    Name string `json:"name" validate:"notBlank"`
}

type interfaceMemberNode struct {
    Child   *interfaceMemberNode `json:"child"`
    Payload any                  `json:"payload"`
}

func buildInterfaceMemberChain(levels int, payload any) *interfaceMemberNode {
    node := &interfaceMemberNode{Payload: payload}

    for level := 1; level < levels; level++ {
        node = &interfaceMemberNode{Child: node}
    }

    return node
}

func TestValidateStruct_DepthCutAnswersForATagReachedThroughAnInterfaceMember(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})

    belowErrors := requireValidationErrors(t, validatorInstance.Validate(testValidationRuntime(), buildInterfaceMemberChain(64, interfaceMemberLeaf{}), ValidateOptions{}))
    if ConstraintNotBlankErrorIsBlank != belowErrors[0].Code() {
        t.Fatalf("expected the tag below the cap to be enforced, got %q", belowErrors.Error())
    }

    pastErrors := requireValidationErrors(t, validatorInstance.Validate(testValidationRuntime(), buildInterfaceMemberChain(65, interfaceMemberLeaf{}), ValidateOptions{}))
    if ErrorNestingDepthExceeded != pastErrors[0].Code() {
        t.Fatalf("expected the cut to report the truncated subtree, got %q", pastErrors.Error())
    }
}

type interfaceSequenceNode struct {
    Children []interfaceSequenceNode `json:"children"`
    Payload  any                     `json:"payload"`
}

func buildInterfaceSequenceChain(levels int, payload any) interfaceSequenceNode {
    node := interfaceSequenceNode{Payload: payload}

    for level := 1; level < levels; level++ {
        node = interfaceSequenceNode{Children: []interfaceSequenceNode{node}}
    }

    return node
}

func TestValidateStruct_DepthCutIgnoresANilInterfaceMemberPastTheLimit(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})

    requireNoValidationErrors(t, validatorInstance.Validate(testValidationRuntime(), buildInterfaceSequenceChain(33, nil), ValidateOptions{}))

    filledErrors := requireValidationErrors(t, validatorInstance.Validate(testValidationRuntime(), buildInterfaceSequenceChain(33, interfaceMemberLeaf{}), ValidateOptions{}))
    if 1 != len(filledErrors) {
        t.Fatalf("expected exactly one error at the cut, got %q", filledErrors.Error())
    }

    if ErrorNestingDepthExceeded != filledErrors[0].Code() {
        t.Fatalf("expected the nesting-depth code, got %q", filledErrors[0].Code())
    }

    if false == strings.HasSuffix(filledErrors[0].Field(), ".payload") {
        t.Fatalf("expected the cut to land on the interface member itself, got %q", filledErrors[0].Field())
    }
}

func TestHoldsNoValidationMember_DistinguishesAnAbsentMemberFromAnEmptyOne(t *testing.T) {
    var absentInterface any

    emptySlice := []interfaceMemberLeaf{}
    emptyMap := map[string]interfaceMemberLeaf{}

    for label, value := range map[string]reflect.Value{
        "nil pointer":   reflect.ValueOf((*interfaceMemberLeaf)(nil)),
        "nil slice":     reflect.ValueOf([]interfaceMemberLeaf(nil)),
        "nil map":       reflect.ValueOf(map[string]interfaceMemberLeaf(nil)),
        "empty slice":   reflect.ValueOf(emptySlice),
        "empty map":     reflect.ValueOf(emptyMap),
        "nil interface": reflect.ValueOf(&absentInterface).Elem(),
    } {
        if false == holdsNoValidationMember(value) {
            t.Fatalf("expected a %s to hold no validation member", label)
        }
    }

    for label, value := range map[string]reflect.Value{
        "filled pointer": reflect.ValueOf(&interfaceMemberLeaf{}),
        "filled slice":   reflect.ValueOf([]interfaceMemberLeaf{{}}),
        "filled map":     reflect.ValueOf(map[string]interfaceMemberLeaf{"key": {}}),
    } {
        if true == holdsNoValidationMember(value) {
            t.Fatalf("expected a %s to hold a validation member", label)
        }
    }
}

type emptyMemberDepthLeaf struct {
    Name string `json:"name" validate:"notBlank"`
}

type emptyMemberDepthWrapper struct {
    Inner   *emptyMemberDepthWrapper        `json:"inner"`
    Items   []emptyMemberDepthLeaf          `json:"items"`
    ItemMap map[string]emptyMemberDepthLeaf `json:"itemMap"`
}

func buildEmptyMemberDepthChain(levels int, items []emptyMemberDepthLeaf) emptyMemberDepthWrapper {
    innermost := &emptyMemberDepthWrapper{
        Items:   items,
        ItemMap: map[string]emptyMemberDepthLeaf{},
    }

    for level := 1; level < levels; level++ {
        innermost = &emptyMemberDepthWrapper{Inner: innermost}
    }

    return *innermost
}

func TestValidateStruct_DepthCutIgnoresAnEmptyMemberPastTheLimit(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})

    requireNoValidationErrors(t, validatorInstance.Validate(testValidationRuntime(), buildEmptyMemberDepthChain(65, []emptyMemberDepthLeaf{}), ValidateOptions{}))

    filledErrors := requireValidationErrors(t, validatorInstance.Validate(testValidationRuntime(), buildEmptyMemberDepthChain(65, []emptyMemberDepthLeaf{{}}), ValidateOptions{}))
    if 1 != len(filledErrors) {
        t.Fatalf("expected only the populated member to be reported, got %q", filledErrors.Error())
    }

    if ErrorNestingDepthExceeded != filledErrors[0].Code() {
        t.Fatalf("expected the nesting-depth code, got %q", filledErrors[0].Code())
    }

    if false == strings.HasSuffix(filledErrors[0].Field(), ".items") {
        t.Fatalf("expected the cut to name the populated member, got %q", filledErrors[0].Field())
    }
}

type declaredDecoderTimePayload struct {
    time.Time
    Name string `json:"name" validate:"notBlank"`
}

func (instance *declaredDecoderTimePayload) UnmarshalJSON(data []byte) error {
    decoded := struct {
        Name string `json:"name"`
    }{}

    if unmarshalErr := json.Unmarshal(data, &decoded); nil != unmarshalErr {
        return unmarshalErr
    }

    instance.Name = decoded.Name

    return nil
}

func TestValidateStruct_ADeclaredDecoderKeepsItsSiblingsValidated(t *testing.T) {
    payload := declaredDecoderTimePayload{}

    if unmarshalErr := json.Unmarshal([]byte(`{"name":"decoded"}`), &payload); nil != unmarshalErr {
        t.Fatalf("unexpected error: %v", unmarshalErr)
    }

    if "decoded" != payload.Name {
        t.Fatalf("expected the declared decoder to populate the sibling, got %q", payload.Name)
    }

    encoded, marshalErr := json.Marshal(payload)
    if nil != marshalErr {
        t.Fatalf("unexpected error: %v", marshalErr)
    }

    if `"0001-01-01T00:00:00Z"` != string(encoded) {
        t.Fatalf("expected the promoted codec to still own the wire form, got %s", encoded)
    }

    validatorInstance := NewValidator(ValidatorConfig{})

    requireNoValidationErrors(t, validatorInstance.Validate(testValidationRuntime(), payload, ValidateOptions{}))

    absentErrors := requireValidationErrors(t, validatorInstance.Validate(testValidationRuntime(), declaredDecoderTimePayload{}, ValidateOptions{}))
    if "name: this field is required" != absentErrors.Error() {
        t.Fatalf("expected the sibling constraint to be enforced, got %q", absentErrors.Error())
    }
}

type validationJsonOnlyDecoder struct {
    Grams int `json:"grams"`
}

func (instance *validationJsonOnlyDecoder) UnmarshalJSON(data []byte) error {
    instance.Grams = 1000

    return nil
}

type validationBothCodecDecoder struct {
    Grams int `json:"grams"`
}

func (instance *validationBothCodecDecoder) UnmarshalJSON(data []byte) error {
    instance.Grams = 1000

    return nil
}

func (instance *validationBothCodecDecoder) UnmarshalText(text []byte) error {
    instance.Grams = 1000

    return nil
}

type textDecoderTimePayload struct {
    time.Time
    validationJsonOnlyDecoder
    Name string `json:"name" validate:"notBlank"`
}

type ambiguousDecoderTimePayload struct {
    time.Time
    validationBothCodecDecoder
    Name string `json:"name" validate:"notBlank"`
}

func TestValidateStruct_APromotedTextDecoderLeavesNoSiblingToValidate(t *testing.T) {
    if true == reflect.PointerTo(reflect.TypeOf(textDecoderTimePayload{})).Implements(reflect.TypeOf((*json.Unmarshaler)(nil)).Elem()) {
        t.Fatalf("expected two equal-depth json decoders to promote no unmarshaler")
    }

    if unmarshalErr := json.Unmarshal([]byte(`{"name":"decoded"}`), &textDecoderTimePayload{}); nil == unmarshalErr {
        t.Fatalf("expected the promoted text decoder to refuse an object body")
    }

    validatorInstance := NewValidator(ValidatorConfig{})

    requireNoValidationErrors(t, validatorInstance.Validate(testValidationRuntime(), textDecoderTimePayload{}, ValidateOptions{}))
}

func TestValidateStruct_AnAmbiguousDecoderKeepsItsSiblingsValidated(t *testing.T) {
    if false == reflect.TypeOf(ambiguousDecoderTimePayload{}).Implements(validationJsonMarshalerInterfaceType) {
        t.Fatalf("expected the time embed to promote its marshaler unopposed")
    }

    payload := ambiguousDecoderTimePayload{}

    if unmarshalErr := json.Unmarshal([]byte(`{"name":"decoded"}`), &payload); nil != unmarshalErr {
        t.Fatalf("unexpected error: %v", unmarshalErr)
    }

    if "decoded" != payload.Name {
        t.Fatalf("expected the object body to populate the sibling, got %q", payload.Name)
    }

    validatorInstance := NewValidator(ValidatorConfig{})

    absentErrors := requireValidationErrors(t, validatorInstance.Validate(testValidationRuntime(), ambiguousDecoderTimePayload{}, ValidateOptions{}))
    if "name: this field is required" != absentErrors.Error() {
        t.Fatalf("expected the sibling constraint to be enforced, got %q", absentErrors.Error())
    }
}

type validationCodecObject struct {
    Cents int `json:"cents"`
}

func (instance validationCodecObject) MarshalJSON() ([]byte, error) {
    return []byte(`{"cents":0}`), nil
}

type validationCodecScalar string

func (instance validationCodecScalar) MarshalJSON() ([]byte, error) {
    return []byte(`"1kg"`), nil
}

type validationTimeHolder struct {
    time.Time
}

type validationCodecCarrier struct {
    validationCodecObject
    Label string `json:"label"`
}

type timeShadowedByAnObjectCodecPayload struct {
    validationCodecObject
    validationTimeHolder
    Name string `json:"name" validate:"notBlank"`
}

type timeShadowedByAScalarCodecPayload struct {
    validationCodecScalar
    validationTimeHolder
    Name string `json:"name" validate:"notBlank"`
}

type timeOutrankingADeeperCodecPayload struct {
    time.Time
    validationCodecCarrier
    Name string `json:"name" validate:"notBlank"`
}

type timeTiedWithACodecPayload struct {
    time.Time
    validationCodecObject
    Name string `json:"name" validate:"notBlank"`
}

type timeCodecCyclePayload struct {
    *timeCodecCyclePayload
    time.Time
    Name string `json:"name" validate:"notBlank"`
}

func TestValidateStruct_AShallowerCodecEmbedShadowingATimeCodecKeepsItsSiblingsValidated(t *testing.T) {
    encoded, marshalErr := json.Marshal(timeShadowedByAnObjectCodecPayload{})
    if nil != marshalErr {
        t.Fatalf("unexpected error: %v", marshalErr)
    }

    if `{"cents":0}` != string(encoded) {
        t.Fatalf("expected the shallower codec to own the wire form, got %s", encoded)
    }

    validatorInstance := NewValidator(ValidatorConfig{})

    validationErrors := requireValidationErrors(t, validatorInstance.Validate(testValidationRuntime(), timeShadowedByAnObjectCodecPayload{}, ValidateOptions{}))
    if "name: this field is required" != validationErrors.Error() {
        t.Fatalf("expected the sibling constraint to be enforced, got %q", validationErrors.Error())
    }
}

func TestValidateStruct_ANonStructCodecEmbedShadowingATimeCodecKeepsItsSiblingsValidated(t *testing.T) {
    encoded, marshalErr := json.Marshal(timeShadowedByAScalarCodecPayload{})
    if nil != marshalErr {
        t.Fatalf("unexpected error: %v", marshalErr)
    }

    if `"1kg"` != string(encoded) {
        t.Fatalf("expected the shallower codec to own the wire form, got %s", encoded)
    }

    validatorInstance := NewValidator(ValidatorConfig{})

    validationErrors := requireValidationErrors(t, validatorInstance.Validate(testValidationRuntime(), timeShadowedByAScalarCodecPayload{}, ValidateOptions{}))
    if "name: this field is required" != validationErrors.Error() {
        t.Fatalf("expected the sibling constraint to be enforced, got %q", validationErrors.Error())
    }
}

func TestValidateStruct_ATimeCodecOutrankingADeeperCodecEmbedLeavesNoSiblingToValidate(t *testing.T) {
    encoded, marshalErr := json.Marshal(timeOutrankingADeeperCodecPayload{})
    if nil != marshalErr {
        t.Fatalf("unexpected error: %v", marshalErr)
    }

    if `"0001-01-01T00:00:00Z"` != string(encoded) {
        t.Fatalf("expected the shallower time codec to own the wire form, got %s", encoded)
    }

    if unmarshalErr := json.Unmarshal([]byte(`{"name":"decoded"}`), &timeOutrankingADeeperCodecPayload{}); nil == unmarshalErr {
        t.Fatalf("expected the promoted time decoder to refuse an object body")
    }

    validatorInstance := NewValidator(ValidatorConfig{})

    requireNoValidationErrors(t, validatorInstance.Validate(testValidationRuntime(), timeOutrankingADeeperCodecPayload{}, ValidateOptions{}))
}

func TestValidateStruct_ATimeCodecTiedWithACodecEmbedKeepsItsSiblingsValidated(t *testing.T) {
    if true == reflect.TypeOf(timeTiedWithACodecPayload{}).Implements(validationJsonMarshalerInterfaceType) {
        t.Fatalf("expected two equal-depth codec embeds to promote no marshaler")
    }

    validatorInstance := NewValidator(ValidatorConfig{})

    validationErrors := requireValidationErrors(t, validatorInstance.Validate(testValidationRuntime(), timeTiedWithACodecPayload{}, ValidateOptions{}))
    if "name: this field is required" != validationErrors.Error() {
        t.Fatalf("expected the sibling constraint to be enforced, got %q", validationErrors.Error())
    }
}

func TestValidateStruct_ATimeCodecBehindAnEmbedCycleKeepsItsSiblingsValidated(t *testing.T) {
    cycleType := reflect.TypeOf(timeCodecCyclePayload{})

    if false == cycleType.Implements(validationJsonMarshalerInterfaceType) {
        t.Fatalf("expected the time embed to promote its marshaler onto the enclosing value")
    }

    origin, depth, resolved := promotedValidationMarshalerOrigin(cycleType, map[reflect.Type]bool{})
    if true == resolved {
        t.Fatalf("expected an unresolvable promotion, got origin %v at depth %d", origin, depth)
    }

    validatorInstance := NewValidator(ValidatorConfig{})

    validationErrors := requireValidationErrors(t, validatorInstance.Validate(testValidationRuntime(), timeCodecCyclePayload{}, ValidateOptions{}))
    if "name: this field is required" != validationErrors.Error() {
        t.Fatalf("expected the sibling constraint to be enforced, got %q", validationErrors.Error())
    }
}

type validationPointerReceiverCodec struct {
    Grams int `json:"grams"`
}

func (instance *validationPointerReceiverCodec) MarshalJSON() ([]byte, error) {
    return []byte(`"1kg"`), nil
}

type pointerReceiverCodecHostPayload struct {
    *validationPointerReceiverCodec
    Name string `json:"name" validate:"notBlank"`
}

func TestPromotedValidationMarshalerOrigin_APointerEmbedWithAPointerReceiverCodecIsUnresolved(t *testing.T) {
    hostType := reflect.TypeOf(pointerReceiverCodecHostPayload{})

    if false == hostType.Implements(validationJsonMarshalerInterfaceType) {
        t.Fatalf("expected the pointer embed to promote its codec onto the enclosing value")
    }

    if true == reflect.TypeOf(validationPointerReceiverCodec{}).Implements(validationJsonMarshalerInterfaceType) {
        t.Fatalf("expected the dereferenced embed to keep its codec out of the value method set")
    }

    origin, depth, resolved := promotedValidationMarshalerOrigin(hostType, map[reflect.Type]bool{})
    if true == resolved {
        t.Fatalf("expected an unresolvable promotion, got origin %v at depth %d", origin, depth)
    }

    if nil != origin || 0 != depth {
        t.Fatalf("expected no origin and a zero depth for an unresolved promotion, got %v at depth %d", origin, depth)
    }

    validatorInstance := NewValidator(ValidatorConfig{})

    validationErrors := requireValidationErrors(t, validatorInstance.Validate(testValidationRuntime(), pointerReceiverCodecHostPayload{}, ValidateOptions{}))
    if "name: this field is required" != validationErrors.Error() {
        t.Fatalf("expected the sibling constraint to be enforced, got %q", validationErrors.Error())
    }
}

type sharedPointerItem struct {
    Name string `json:"name" validate:"notBlank"`
}

type sharedPointerBatch struct {
    Primary   *sharedPointerItem `json:"primary"`
    Secondary *sharedPointerItem `json:"secondary"`
}

func TestValidator_SharedPointerIsValidatedUnderEveryPath(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})

    shared := &sharedPointerItem{Name: ""}

    validationErrors := requireValidationErrors(t, validatorInstance.Validate(testValidationRuntime(), sharedPointerBatch{Primary: shared, Secondary: shared}, ValidateOptions{}))

    if 2 != len(validationErrors) {
        t.Fatalf("expected the shared pointer to be validated under both paths, got %d errors: %v", len(validationErrors), validationErrors)
    }

    fields := map[string]bool{}
    for _, validationError := range validationErrors {
        fields[validationError.Field()] = true
    }

    if false == fields["primary.name"] || false == fields["secondary.name"] {
        t.Fatalf("expected errors under both primary.name and secondary.name, got %v", fields)
    }
}

type typedNilErrorConstraint struct{}

func (instance *typedNilErrorConstraint) Validate(validationContext validationcontract.ValidationContext, value any) validationcontract.ValidationError {
    var typedNil *ValidationError

    return typedNil
}

type typedNilErrorPayload struct {
    Value string `json:"value" validate:"typedNilError"`
}

func TestValidator_TypedNilConstraintErrorIsSuccess(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})
    validatorInstance.RegisterConstraint("typedNilError", &typedNilErrorConstraint{})

    requireNoValidationErrors(t, validatorInstance.Validate(testValidationRuntime(), typedNilErrorPayload{Value: "anything"}, ValidateOptions{}))
}

func TestValidator_CreateConstraintWithParametersRefusesUnregisteredName(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})

    constraint, ok, refusalCause := validatorInstance.createConstraintWithParameters("neverRegistered", nil)

    if nil != constraint || true == ok {
        t.Fatalf("expected an unregistered name to fail closed, got constraint=%v ok=%v", constraint, ok)
    }

    if "" == refusalCause {
        t.Fatalf("expected a refusal cause for an unregistered name")
    }
}

type refusalCausePayload struct {
    Name string `json:"name" validate:"min(value=abc)"`
}

func TestValidator_ParameterRefusalCauseReachesTheErrorContext(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})

    validationErrors := requireValidationErrors(t, validatorInstance.Validate(testValidationRuntime(), refusalCausePayload{Name: "anything"}, ValidateOptions{}))

    validationError, ok := validationErrors[0].(*ValidationError)
    if false == ok {
        t.Fatalf("expected *ValidationError, got %T", validationErrors[0])
    }

    cause, exists := validationError.Context()["cause"].(string)
    if false == exists || false == strings.Contains(cause, "invalid min length parameter") {
        t.Fatalf("expected the WithParameters refusal reason in the error context, got %v", validationError.Context())
    }
}

var settlementProbeCalls atomic.Int64
var settlementProbeFirstEntered = make(chan struct{})
var settlementProbeFirstRelease = make(chan struct{})

type settlementProbeCodec struct {
    time.Time
    Label string `json:"label" validate:"notBlank"`
}

func (instance *settlementProbeCodec) UnmarshalJSON(data []byte) error {
    call := settlementProbeCalls.Add(1)

    if 1 == call {
        close(settlementProbeFirstEntered)
        <-settlementProbeFirstRelease

        return exception.NewError("refusing the empty object", nil, nil)
    }

    return nil
}

func TestValidator_TimeCodecVerdictSettlesOnTheFirstStored(t *testing.T) {
    structType := reflect.TypeOf(settlementProbeCodec{})

    if cached, exists := validationTimeCodecCache.Load(structType); true == exists {
        if true == cached.(bool) {
            t.Fatalf("expected the settled verdict to remain the first stored one")
        }

        return
    }

    firstVerdict := make(chan bool)

    go func() {
        firstVerdict <- promotesValidationTimeCodec(structType)
    }()

    <-settlementProbeFirstEntered

    secondVerdict := promotesValidationTimeCodec(structType)
    if true == secondVerdict {
        t.Fatalf("expected the unblocked probe to conclude the type accepts an object body")
    }

    close(settlementProbeFirstRelease)

    if true == <-firstVerdict {
        t.Fatalf("expected the held-open probe to adopt the already-published verdict instead of overwriting it")
    }

    if cached, exists := validationTimeCodecCache.Load(structType); false == exists || true == cached.(bool) {
        t.Fatalf("expected the cached verdict to stay the first stored one, got %v (exists=%v)", cached, exists)
    }
}

func TestValidator_RegisterConstraintRefusesTheThreeShapesNoTagCanEverName(t *testing.T) {
    for _, testCase := range []struct {
        name            string
        constraintName  string
        constraint      validationcontract.Constraint
        expectedMessage string
    }{
        {
            name:            "an empty name",
            constraintName:  "",
            constraint:      &Alpha{},
            expectedMessage: "constraint name is empty",
        },
        {
            name:            "a padded name",
            constraintName:  " alpha",
            constraint:      &Alpha{},
            expectedMessage: "constraint name must not contain leading or trailing whitespace",
        },
        {
            name:            "a trailing-padded name",
            constraintName:  "alpha ",
            constraint:      &Alpha{},
            expectedMessage: "constraint name must not contain leading or trailing whitespace",
        },
        {
            name:            "an untyped nil instance",
            constraintName:  "custom",
            constraint:      nil,
            expectedMessage: "constraint instance is nil",
        },
        {
            name:            "a typed nil instance",
            constraintName:  "custom",
            constraint:      (*Alpha)(nil),
            expectedMessage: "constraint instance is nil",
        },
    } {
        t.Run(testCase.name, func(t *testing.T) {
            validator := NewValidator(ValidatorConfig{})

            testhelper.AssertPanicsWithError(
                t,
                func() {
                    validator.RegisterConstraint(testCase.constraintName, testCase.constraint)
                },
                testCase.expectedMessage,
            )
        })
    }
}

func TestRefusesValidationObjectBody_APanickingDecoderCountsAsAccepting(t *testing.T) {
    if true == refusesValidationObjectBody(reflect.TypeOf(panickingDecodeTarget{})) {
        t.Fatalf("expected a panicking decoder to count as accepting the object body")
    }

    if true == refusesValidationObjectBody(reflect.TypeOf(struct{ Name string }{})) {
        t.Fatalf("expected a plain struct to accept an empty object body")
    }

    if false == refusesValidationObjectBody(reflect.TypeOf(time.Time{})) {
        t.Fatalf("expected a type whose body must be a string to refuse an empty object body")
    }
}

type panickingDecodeTarget struct {
    Name string `json:"name" validate:"notBlank"`
}

func (instance *panickingDecodeTarget) UnmarshalJSON(payload []byte) error {
    panic("decoder exploded")
}

func TestValidator_AByteSliceIsAScalarPayloadRatherThanASequence(t *testing.T) {
    validator := NewValidator(ValidatorConfig{})

    type payloadHolder struct {
        Blob    []byte `json:"blob"`
        Members []struct {
            Name string `json:"name" validate:"notBlank"`
        } `json:"members"`
    }

    validateErr := validator.Validate(testValidationRuntime(), payloadHolder{
        Blob: []byte{0, 1, 2, 3},
        Members: []struct {
            Name string `json:"name" validate:"notBlank"`
        }{
            {Name: ""},
        },
    }, ValidateOptions{})

    errors := validationErrorsFrom(t, validateErr)

    if 1 != len(errors) {
        t.Fatalf("expected exactly the one nested failure, got %#v", errors)
    }

    if "members[0].name" != errors[0].Field() {
        t.Fatalf("expected the failure to name the nested member, got %q", errors[0].Field())
    }
}

func validationErrorsFrom(t *testing.T, validateErr error) ValidationErrors {
    t.Helper()

    if nil == validateErr {
        t.Fatalf("expected validation to fail")
    }

    errors, isValidationErrors := validateErr.(ValidationErrors)
    if false == isValidationErrors {
        t.Fatalf("expected ValidationErrors, got %T: %v", validateErr, validateErr)
    }

    return errors
}

func TestValidator_TheFieldNameFollowsEncodingJsonsOwnReadingOfTheTag(t *testing.T) {
    validator := NewValidator(ValidatorConfig{})

    type tagShapes struct {
        OptionsOnly string `json:",omitempty" validate:"notBlank"`
        Renamed     string `json:"renamed,omitempty" validate:"notBlank"`
        Plain       string `validate:"notBlank"`
    }

    errors := validationErrorsFrom(t, validator.Validate(testValidationRuntime(), tagShapes{}, ValidateOptions{}))

    reported := map[string]bool{}
    for _, validationError := range errors {
        reported[validationError.Field()] = true
    }

    for _, expectedField := range []string{"OptionsOnly", "renamed", "Plain"} {
        if false == reported[expectedField] {
            t.Fatalf("expected a failure under %q, got %#v", expectedField, reported)
        }
    }

    if true == reported[""] {
        t.Fatalf("expected no failure to be reported under an empty field name, got %#v", reported)
    }
}

func TestValidator_AnEmbedWithAJsonNameIsAnObjectRatherThanAPromotion(t *testing.T) {
    validator := NewValidator(ValidatorConfig{})

    errors := validationErrorsFrom(t, validator.Validate(testValidationRuntime(), embedHolder{}, ValidateOptions{}))

    reported := map[string]bool{}
    for _, validationError := range errors {
        reported[validationError.Field()] = true
    }

    if false == reported["named.inner"] {
        t.Fatalf("expected the named embed to be validated under its own path, got %#v", reported)
    }

    if false == reported["promoted"] {
        t.Fatalf("expected the plain embed to be validated as a promotion, got %#v", reported)
    }
}

type NamedEmbed struct {
    Inner string `json:"inner" validate:"notBlank"`
}

type PlainEmbed struct {
    Promoted string `json:"promoted" validate:"notBlank"`
}

type embedHolder struct {
    NamedEmbed `json:"named"`
    PlainEmbed
}

type NestedEmbedTagCore struct {
    Value string `json:"value"`
}

type nestedEmbedTagHolder struct {
    NestedEmbedTagCore `validate:"notBlank"`
}

type nestedEmbedTagPayload struct {
    Inner nestedEmbedTagHolder `json:"inner"`
}

func TestValidateStruct_AnEmbedsOwnTagReportsUnderTheParentsPath(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})

    validationErrors := requireValidationErrors(t, validatorInstance.Validate(testValidationRuntime(), nestedEmbedTagPayload{}, ValidateOptions{}))

    if "inner.NestedEmbedTagCore: the rule cannot pass for the field's type" != validationErrors.Error() {
        t.Fatalf("expected the embed's own tag to report under the parent's path, got %q", validationErrors.Error())
    }
}

type DashExcludedEmbedCore struct {
    Value string `json:"value" validate:"notBlank"`
}

type dashExcludedEmbedPayload struct {
    DashExcludedEmbedCore `json:"-"`
}

func TestIsPromotedValidationEmbed_ADashTaggedEmbedIsNeitherFlattenedNorNamed(t *testing.T) {
    encoded, marshalErr := json.Marshal(dashExcludedEmbedPayload{})
    if nil != marshalErr {
        t.Fatalf("unexpected error: %v", marshalErr)
    }

    if `{}` != string(encoded) {
        t.Fatalf("expected encoding/json to drop the dash-tagged embed, got %s", encoded)
    }

    validatorInstance := NewValidator(ValidatorConfig{})

    requireNoValidationErrors(t, validatorInstance.Validate(testValidationRuntime(), dashExcludedEmbedPayload{}, ValidateOptions{}))
}

type tiedTimeLeft struct {
    time.Time
}

type tiedTimeRight struct {
    time.Time
}

type tiedTimeCarrier struct {
    tiedTimeLeft
    tiedTimeRight
}

func (instance tiedTimeCarrier) MarshalJSON() ([]byte, error) {
    return []byte(`"carrier"`), nil
}

func (instance *tiedTimeCarrier) UnmarshalJSON(data []byte) error {
    return exception.NewError("carrier accepts no object body", nil, nil)
}

type tiedTimeHostPayload struct {
    tiedTimeCarrier
    Name string `json:"name" validate:"notBlank"`
}

func TestValidateStruct_ANestedCodecTieResolvesToTheCarrierAndKeepsItsSiblingsValidated(t *testing.T) {
    origin, depth, resolved := promotedValidationMarshalerOrigin(reflect.TypeOf(tiedTimeCarrier{}), map[reflect.Type]bool{})
    if false == resolved || 0 != depth || reflect.TypeOf(tiedTimeCarrier{}) != origin {
        t.Fatalf("expected the equal-depth tie to resolve to the carrier itself, got %v at depth %d (resolved=%v)", origin, depth, resolved)
    }

    validatorInstance := NewValidator(ValidatorConfig{})

    validationErrors := requireValidationErrors(t, validatorInstance.Validate(testValidationRuntime(), tiedTimeHostPayload{}, ValidateOptions{}))
    if "name: this field is required" != validationErrors.Error() {
        t.Fatalf("expected the sibling constraint to be enforced, got %q", validationErrors.Error())
    }
}

type WalkedPointerEmbedCore struct {
    Value string `json:"value" validate:"notBlank"`
}

type walkedPointerEmbedPayload struct {
    *WalkedPointerEmbedCore
}

func TestValidator_ANonNilPointerEmbedIsWalkedThroughItsValue(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})

    validationErrors := requireValidationErrors(t, validatorInstance.Validate(testValidationRuntime(), walkedPointerEmbedPayload{WalkedPointerEmbedCore: &WalkedPointerEmbedCore{}}, ValidateOptions{}))

    if "value: this field is required" != validationErrors.Error() {
        t.Fatalf("expected the pointee's constraint to be enforced through the pointer embed, got %q", validationErrors.Error())
    }
}

type typedNilWithParametersConstraint struct{}

func (instance *typedNilWithParametersConstraint) Validate(validationContext validationcontract.ValidationContext, value any) validationcontract.ValidationError {
    return nil
}

func (instance *typedNilWithParametersConstraint) WithParameters(parameters map[string]string) (validationcontract.Constraint, error) {
    return (*typedNilWithParametersConstraint)(nil), nil
}

func TestValidator_BuildConstraintWithParametersRefusesATypedNilConstruction(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})
    validatorInstance.RegisterConstraint("typedNilFromParameters", &typedNilWithParametersConstraint{})

    constraint, ok, refusalCause := validatorInstance.createConstraintWithParameters("typedNilFromParameters", map[string]string{"value": "x"})

    if nil != constraint || true == ok {
        t.Fatalf("expected a typed-nil construction to fail closed, got constraint=%v ok=%v", constraint, ok)
    }

    if "constraint construction returned nil" != refusalCause {
        t.Fatalf("expected the typed-nil refusal cause, got %q", refusalCause)
    }
}

func TestValidator_TheRefusedTagSegmentReachesTheErrorContext(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})

    err := validatorInstance.Validate(testValidationRuntime(), payloadWithInvalidTag{Name: "x"}, ValidateOptions{})
    validationErrors := requireValidationErrors(t, err)

    validationError, ok := validationErrors[0].(*ValidationError)
    if false == ok {
        t.Fatalf("expected *ValidationError")
    }

    context := validationError.Context()
    if nil == context {
        t.Fatalf("expected the syntax error to carry a context")
    }

    part, exists := context["part"]
    if false == exists {
        t.Fatalf("expected the refused segment under `part`, got context %v", context)
    }

    if "min(1))" != part {
        t.Fatalf("expected the refused segment to be named, got %v", part)
    }
}

type sharedSubtreeNode struct {
    Name  string             `json:"name" validate:"notBlank"`
    Left  *sharedSubtreeNode `json:"left"`
    Right *sharedSubtreeNode `json:"right"`
}

func buildSharedSubtree(levels int) *sharedSubtreeNode {
    node := &sharedSubtreeNode{Name: "leaf"}
    for level := 0; level < levels; level++ {
        name := "node"
        if levels-3 == level {
            name = ""
        }

        node = &sharedSubtreeNode{Name: name, Left: node, Right: node}
    }

    return node
}

func TestValidator_ASharedSubtreeIsWalkedOnceAndReportedUnderEveryPath(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})

    started := time.Now()
    validationErrors := requireValidationErrors(t, validatorInstance.Validate(testValidationRuntime(), buildSharedSubtree(20), ValidateOptions{}))
    elapsed := time.Since(started)

    if 500*time.Millisecond < elapsed {
        t.Fatalf("expected the shared subtree to be walked once per depth, the walk took %s", elapsed)
    }

    fields := map[string]bool{}
    for _, validationError := range validationErrors {
        fields[validationError.Field()] = true
    }

    expected := []string{"left.left.name", "left.right.name", "right.left.name", "right.right.name"}
    if len(expected) != len(validationErrors) {
        t.Fatalf("expected the invalid node under its %d paths, got %d errors: %v", len(expected), len(validationErrors), fields)
    }

    for _, field := range expected {
        if false == fields[field] {
            t.Fatalf("expected an error under %q, got %v", field, fields)
        }
    }
}

type sharedDepthItem struct {
    Name string `json:"name" validate:"notBlank"`
}

type sharedDepthHolder struct {
    Inner *sharedDepthItem `json:"inner"`
}

type sharedDepthLink struct {
    Next   *sharedDepthLink   `json:"next"`
    Holder *sharedDepthHolder `json:"holder"`
}

type sharedDepthRoot struct {
    Shallow *sharedDepthHolder `json:"shallow"`
    Deep    *sharedDepthLink   `json:"deep"`
}

func TestValidator_ASharedPointerReachedAtTwoDepthsIsWalkedAtEach(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{MaxRenderedPathLength: bound.Of(1024)})

    holder := &sharedDepthHolder{Inner: &sharedDepthItem{Name: ""}}

    deep := &sharedDepthLink{Holder: holder}
    for link := 0; link < 64; link++ {
        deep = &sharedDepthLink{Next: deep}
    }

    validationErrors := requireValidationErrors(t, validatorInstance.Validate(testValidationRuntime(), sharedDepthRoot{Shallow: holder, Deep: deep}, ValidateOptions{}))

    codesByPrefix := map[string][]string{}
    for _, validationError := range validationErrors {
        prefix := strings.SplitN(validationError.Field(), ".", 2)[0]
        codesByPrefix[prefix] = append(codesByPrefix[prefix], validationError.Code())
    }

    if 1 != len(codesByPrefix["shallow"]) || ConstraintNotBlankErrorIsBlank != codesByPrefix["shallow"][0] {
        t.Fatalf("expected the shallow path to report the blank inner name, got %v", codesByPrefix)
    }

    if 1 != len(codesByPrefix["deep"]) || ErrorNestingDepthExceeded != codesByPrefix["deep"][0] {
        t.Fatalf("expected the deep path to be cut at the cap instead of answering the shallow walk, got %v", codesByPrefix)
    }
}

type ownFieldConstraintError struct {
    field string
}

func (instance *ownFieldConstraintError) Field() string           { return instance.field }
func (instance *ownFieldConstraintError) Message() string         { return "own message" }
func (instance *ownFieldConstraintError) Code() string            { return "own_code" }
func (instance *ownFieldConstraintError) Context() map[string]any { return nil }
func (instance *ownFieldConstraintError) Error() string           { return instance.field + ": own message" }

type ownFieldConstraint struct{}

func (instance *ownFieldConstraint) Validate(validationContext validationcontract.ValidationContext, value any) validationcontract.ValidationError {
    return &ownFieldConstraintError{field: "custom"}
}

type ownTypeConstraint struct{}

func (instance *ownTypeConstraint) Validate(validationContext validationcontract.ValidationContext, value any) validationcontract.ValidationError {
    return &ownFieldConstraintError{field: validationContext.Field}
}

type ownFieldPackageTypeConstraint struct{}

func (instance *ownFieldPackageTypeConstraint) Validate(validationContext validationcontract.ValidationContext, value any) validationcontract.ValidationError {
    return NewValidationError("custom", "own message", "own_code", nil)
}

func TestValidator_AConstraintErrorWithItsOwnFieldIsAnsweredVerbatimUnderEveryPath(t *testing.T) {
    type sharedAddress struct {
        Zip string `validate:"ownField"`
    }
    type order struct {
        Billing  *sharedAddress
        Shipping *sharedAddress
    }

    validator := NewValidator(ValidatorConfig{})
    validator.RegisterConstraint("ownField", &ownFieldConstraint{})

    shared := &sharedAddress{}
    errors := requireValidationErrors(t, validator.Validate(testValidationRuntime(), &order{Billing: shared, Shipping: shared}, ValidateOptions{}))

    if 2 != len(errors) {
        t.Fatalf("expected the shared pointer reported under both paths, got %v", errors)
    }

    for _, validationError := range errors {
        if "custom" != validationError.Field() {
            t.Fatalf("expected the constraint's own field kept verbatim, got %q", validationError.Field())
        }

        if _, ownType := validationError.(*ownFieldConstraintError); false == ownType {
            t.Fatalf("expected the constraint's own error type kept under every path, got %T", validationError)
        }
    }
}

func TestValidator_AConstraintErrorOfItsOwnTypeKeepsItsTypeAndItsPathUnderEveryPath(t *testing.T) {
    type sharedAddress struct {
        Zip string `validate:"ownType"`
    }
    type order struct {
        Billing  *sharedAddress
        Shipping *sharedAddress
    }

    validator := NewValidator(ValidatorConfig{})
    validator.RegisterConstraint("ownType", &ownTypeConstraint{})

    shared := &sharedAddress{}
    errors := requireValidationErrors(t, validator.Validate(testValidationRuntime(), &order{Billing: shared, Shipping: shared}, ValidateOptions{}))

    if 2 != len(errors) {
        t.Fatalf("expected the shared pointer reported under both paths, got %v", errors)
    }

    fields := []string{errors[0].Field(), errors[1].Field()}
    if "Billing.Zip" != fields[0] || "Shipping.Zip" != fields[1] {
        t.Fatalf("expected the constraint to spell each path itself, got %v", fields)
    }

    for _, validationError := range errors {
        if _, ownType := validationError.(*ownFieldConstraintError); false == ownType {
            t.Fatalf("expected the constraint's own error type kept under every path, got %T", validationError)
        }
    }
}

type pathPrefixedOwnFieldConstraint struct{}

func (instance *pathPrefixedOwnFieldConstraint) Validate(validationContext validationcontract.ValidationContext, value any) validationcontract.ValidationError {
    return NewValidationError("BillingLine", "own message", "own_code", nil)
}

func TestValidator_AnOwnFieldThatOnlyBeginsWithThePathTextIsAnsweredVerbatimUnderEveryPath(t *testing.T) {
    type sharedAddress struct {
        Zip string `validate:"pathPrefixedOwnField"`
    }
    type order struct {
        Billing  *sharedAddress
        Shipping *sharedAddress
    }

    validator := NewValidator(ValidatorConfig{})
    validator.RegisterConstraint("pathPrefixedOwnField", &pathPrefixedOwnFieldConstraint{})

    shared := &sharedAddress{}
    errors := requireValidationErrors(t, validator.Validate(testValidationRuntime(), &order{Billing: shared, Shipping: shared}, ValidateOptions{}))

    if 2 != len(errors) || "BillingLine" != errors[0].Field() || "BillingLine" != errors[1].Field() {
        t.Fatalf("expected the constraint's own field kept verbatim under both paths, got %v", errors)
    }
}

func TestFieldLiesUnderPath_ReadsTheWalksGrammarNotTheText(t *testing.T) {
    for field, expected := range map[string]bool{"Billing": true, "Billing.Zip": true, "Billing[0]": true, "BillingLine": false, "Bill": false, "Shipping.Zip": false} {
        if expected != fieldLiesUnderPath(field, "Billing") {
            t.Fatalf("expected %q under Billing to answer %v", field, expected)
        }
    }
}

func TestValidator_APackageErrorUnderAFieldOfItsOwnIsAnsweredVerbatimUnderEveryPath(t *testing.T) {
    type sharedAddress struct {
        Zip string `validate:"ownFieldPackageType"`
    }
    type order struct {
        Billing  *sharedAddress
        Shipping *sharedAddress
    }

    validator := NewValidator(ValidatorConfig{})
    validator.RegisterConstraint("ownFieldPackageType", &ownFieldPackageTypeConstraint{})

    shared := &sharedAddress{}
    errors := requireValidationErrors(t, validator.Validate(testValidationRuntime(), &order{Billing: shared, Shipping: shared}, ValidateOptions{}))

    if 2 != len(errors) || "custom" != errors[0].Field() || "custom" != errors[1].Field() {
        t.Fatalf("expected the constraint's own field kept verbatim under both paths, got %v", errors)
    }
}

func hugeMapKeyBody(member string, keyLength int, element string, count int) []byte {
    builder := strings.Builder{}
    builder.WriteString(`{"` + member + `":{"`)
    builder.WriteString(strings.Repeat("a", keyLength))
    builder.WriteString(`":[`)
    for index := 0; index < count; index++ {
        if 0 < index {
            builder.WriteString(",")
        }
        builder.WriteString(element)
    }
    builder.WriteString(`]}}`)

    return []byte(builder.String())
}

func validationAllocation(validator *Validator, payload any) (uint64, error) {
    runtime.GC()

    var before runtime.MemStats
    runtime.ReadMemStats(&before)

    err := validator.Validate(testValidationRuntime(), payload, ValidateOptions{})

    var after runtime.MemStats
    runtime.ReadMemStats(&after)

    return after.TotalAlloc - before.TotalAlloc, err
}

/* a hundred times the body: a walk spends a path segment of a few dozen bytes per element */
const hugeMapKeyAllocationCeiling = 100

func TestValidator_AHugeMapKeyAboveAListOfStringsCostsAllocationLinearInTheBody(t *testing.T) {
    type payload struct {
        Tags map[string][]string `json:"tags"`
    }

    body := hugeMapKeyBody("tags", 128*1024, `""`, 40000)

    target := payload{}
    if err := json.Unmarshal(body, &target); nil != err {
        t.Fatalf("unexpected decode error: %v", err)
    }

    allocated, err := validationAllocation(NewValidator(ValidatorConfig{}), &target)
    if nil != err {
        t.Fatalf("expected no error, got %v", err)
    }

    t.Logf("body %d bytes, allocated %d bytes, ceiling %d bytes", len(body), allocated, hugeMapKeyAllocationCeiling*len(body))

    if uint64(hugeMapKeyAllocationCeiling*len(body)) < allocated {
        t.Fatalf("expected at most %d bytes allocated for a %d-byte body, got %d", hugeMapKeyAllocationCeiling*len(body), len(body), allocated)
    }
}

func TestValidator_AHugeMapKeyUnderAnInterfaceFieldCostsAllocationLinearInTheBody(t *testing.T) {
    type payload struct {
        Metadata any `json:"metadata"`
    }

    body := hugeMapKeyBody("metadata", 128*1024, `0`, 60000)

    target := payload{}
    if err := json.Unmarshal(body, &target); nil != err {
        t.Fatalf("unexpected decode error: %v", err)
    }

    allocated, err := validationAllocation(NewValidator(ValidatorConfig{}), &target)
    if nil != err {
        t.Fatalf("expected no error, got %v", err)
    }

    t.Logf("body %d bytes, allocated %d bytes, ceiling %d bytes", len(body), allocated, hugeMapKeyAllocationCeiling*len(body))

    if uint64(hugeMapKeyAllocationCeiling*len(body)) < allocated {
        t.Fatalf("expected at most %d bytes allocated for a %d-byte body, got %d", hugeMapKeyAllocationCeiling*len(body), len(body), allocated)
    }
}

func TestValidator_AHugeMapKeyAboveFailingElementsKeepsTheErrorsAndTheirAllocationSmall(t *testing.T) {
    type item struct {
        Name string `json:"name" validate:"notBlank"`
    }
    type payload struct {
        Groups map[string][]item `json:"groups"`
    }

    body := hugeMapKeyBody("groups", 128*1024, `{}`, maxValidationErrors)

    target := payload{}
    if err := json.Unmarshal(body, &target); nil != err {
        t.Fatalf("unexpected decode error: %v", err)
    }

    allocated, err := validationAllocation(NewValidator(ValidatorConfig{}), &target)
    errors := requireValidationErrors(t, err)

    if maxValidationErrors != len(errors) {
        t.Fatalf("expected %d errors, got %d", maxValidationErrors, len(errors))
    }

    for _, validationError := range errors {
        if 256 < len(validationError.Field()) {
            t.Fatalf("expected a field name of at most 256 bytes, got %d", len(validationError.Field()))
        }
    }

    t.Logf("body %d bytes, allocated %d bytes, ceiling %d bytes", len(body), allocated, hugeMapKeyAllocationCeiling*len(body))

    if uint64(hugeMapKeyAllocationCeiling*len(body)) < allocated {
        t.Fatalf("expected at most %d bytes allocated for a %d-byte body, got %d", hugeMapKeyAllocationCeiling*len(body), len(body), allocated)
    }
}

func TestValidator_ADeepDocumentOfLongKeysAboveAListCostsAllocationLinearInTheBody(t *testing.T) {
    type payload struct {
        Metadata any `json:"metadata"`
    }

    builder := strings.Builder{}
    builder.WriteString(`{"metadata":`)
    for level := 0; level < 20; level++ {
        builder.WriteString(`{"` + strings.Repeat(string(rune('a'+level)), 128) + `":`)
    }
    builder.WriteString(`[0`)
    builder.WriteString(strings.Repeat(`,0`, 60000))
    builder.WriteString(`]`)
    builder.WriteString(strings.Repeat(`}`, 20))
    builder.WriteString(`}`)
    body := []byte(builder.String())

    target := payload{}
    if err := json.Unmarshal(body, &target); nil != err {
        t.Fatalf("unexpected decode error: %v", err)
    }

    allocated, err := validationAllocation(NewValidator(ValidatorConfig{}), &target)
    if nil != err {
        t.Fatalf("expected no error, got %v", err)
    }

    t.Logf("body %d bytes, allocated %d bytes, ceiling %d bytes", len(body), allocated, hugeMapKeyAllocationCeiling*len(body))

    if uint64(hugeMapKeyAllocationCeiling*len(body)) < allocated {
        t.Fatalf("expected at most %d bytes allocated for a %d-byte body, got %d", hugeMapKeyAllocationCeiling*len(body), len(body), allocated)
    }
}

func TestValidator_AMapKeyUpToTheBoundKeepsItsWholeNameInTheErrorField(t *testing.T) {
    type item struct {
        Name string `json:"name" validate:"notBlank"`
    }
    type payload struct {
        Groups map[string][]item `json:"groups"`
    }

    for _, key := range []string{"primary", strings.Repeat("k", maxRenderedMapKeyLength)} {
        errors := requireValidationErrors(t, NewValidator(ValidatorConfig{}).Validate(testValidationRuntime(), &payload{Groups: map[string][]item{key: {{}}}}, ValidateOptions{}))

        expected := "groups[" + key + "][0].name"
        if 1 != len(errors) || expected != errors[0].Field() {
            t.Fatalf("expected the field %q, got %v", expected, errors)
        }
    }
}

func TestValidator_AMapKeyOverTheBoundIsTruncatedWithTheMarkerInTheErrorField(t *testing.T) {
    type item struct {
        Name string `json:"name" validate:"notBlank"`
    }
    type payload struct {
        Groups map[string][]item `json:"groups"`
    }

    key := strings.Repeat("k", maxRenderedMapKeyLength+1)
    errors := requireValidationErrors(t, NewValidator(ValidatorConfig{}).Validate(testValidationRuntime(), &payload{Groups: map[string][]item{key: {{}}}}, ValidateOptions{}))

    expected := "groups[" + key[:maxRenderedMapKeyLength] + truncatedMapKeyMarker + "][0].name"
    if 1 != len(errors) || expected != errors[0].Field() {
        t.Fatalf("expected the field %q, got %v", expected, errors)
    }
}

func TestValidator_AMapKeyTruncatedInsideARuneIsCutOnTheRuneBoundary(t *testing.T) {
    type payload struct {
        Groups map[string][]testPayload `json:"groups"`
    }

    key := "a" + strings.Repeat("é", maxRenderedMapKeyLength)
    errors := requireValidationErrors(t, NewValidator(ValidatorConfig{}).Validate(testValidationRuntime(), &payload{Groups: map[string][]testPayload{key: {{}}}}, ValidateOptions{}))

    expectedPrefix := "groups[" + key[:maxRenderedMapKeyLength-1] + truncatedMapKeyMarker + "][0]."
    for _, validationError := range errors {
        if false == strings.HasPrefix(validationError.Field(), expectedPrefix) || false == utf8.ValidString(validationError.Field()) {
            t.Fatalf("expected a valid field under %q, got %q", expectedPrefix, validationError.Field())
        }
    }
}

func TestValidationPath_SpellsTheWalksGrammar(t *testing.T) {
    var root *validationPath

    cases := map[string]*validationPath{
        "":                 root,
        "name":             root.member("name"),
        "[0]":              root.element(0),
        "[key].name":       root.entry(reflect.ValueOf("key"), maxRenderedMapKeyLength).member("name"),
        "items[3].tags[x]": root.member("items").element(3).member("tags").entry(reflect.ValueOf("x"), maxRenderedMapKeyLength),
    }

    for expected, path := range cases {
        if expected != path.String() {
            t.Fatalf("expected %q, got %q", expected, path.String())
        }
    }
}

func deepLongKeyDocument(levels int, element string, count int) ([]byte, string) {
    builder := strings.Builder{}
    builder.WriteString(`{"metadata":`)

    path := "metadata"
    for level := 0; level < levels; level++ {
        key := strings.Repeat(string(rune('a'+level%26)), 128)
        builder.WriteString(`{"` + key + `":`)
        path = path + "[" + key + "]"
    }

    builder.WriteString(`[` + element)
    builder.WriteString(strings.Repeat(`,`+element, count-1))
    builder.WriteString(`]`)
    builder.WriteString(strings.Repeat(`}`, levels))
    builder.WriteString(`}`)

    return []byte(builder.String()), path
}

func TestValidator_ADeepListOfTruncatedListsAnswersOneDepthCutUnderTheListsPathWithinTheAllocationCeiling(t *testing.T) {
    type payload struct {
        Metadata any `json:"metadata"`
    }

    body, listPath := deepLongKeyDocument(63, `[0]`, 61499)

    target := payload{}
    if err := json.Unmarshal(body, &target); nil != err {
        t.Fatalf("unexpected decode error: %v", err)
    }

    allocated, err := validationAllocation(NewValidator(ValidatorConfig{}), &target)
    errors := requireValidationErrors(t, err)

    t.Logf("body %d bytes, allocated %d bytes, ceiling %d bytes", len(body), allocated, hugeMapKeyAllocationCeiling*len(body))

    if uint64(hugeMapKeyAllocationCeiling*len(body)) < allocated {
        t.Fatalf("expected at most %d bytes allocated for a %d-byte body, got %d", hugeMapKeyAllocationCeiling*len(body), len(body), allocated)
    }

    expectedField := truncatedPathMarker + listPath[len(listPath)-maxRenderedPathLength:]
    if 1 != len(errors) || ErrorNestingDepthExceeded != errors[0].Code() || expectedField != errors[0].Field() {
        t.Fatalf("expected one depth-cut entry under the list's path cut at its head, got %d entries, the first of code %q under a %d-byte field", len(errors), errors[0].Code(), len(errors[0].Field()))
    }
}

func buildFreeFormNestingAbove(levels int, members map[string]any) (map[string]any, string) {
    current := members
    path := "metadata"

    for level := 1; level < levels; level++ {
        current = map[string]any{"k": current}
        path = path + "[k]"
    }

    return current, path
}

func TestValidator_ATruncatedMapOfNonEmptyMembersAnswersOneEntryUnderTheMapsPath(t *testing.T) {
    metadata, mapPath := buildFreeFormNestingAbove(64, map[string]any{
        "first":  map[string]any{"leaf": "value"},
        "second": []any{"value"},
        "third":  map[string]any{"leaf": "value"},
    })

    errors := requireValidationErrors(t, NewValidator(ValidatorConfig{}).Validate(testValidationRuntime(), freeFormPayload{Name: "given", Metadata: metadata}, ValidateOptions{}))

    if 1 != len(errors) || ErrorNestingDepthExceeded != errors[0].Code() || mapPath != errors[0].Field() {
        t.Fatalf("expected one depth-cut entry under %q, got %q", mapPath, errors.Error())
    }

    if maxNestedValidationDepth != errors[0].Context()["maxDepth"] {
        t.Fatalf("expected the depth-cut context, got %v", errors[0].Context())
    }
}

func TestValidator_ATruncatedContainerOfNullOrEmptyMembersAnswersNoEntry(t *testing.T) {
    metadata, _ := buildFreeFormNestingAbove(64, map[string]any{
        "absent": nil,
        "map":    map[string]any{},
        "list":   []any{},
    })

    requireNoValidationErrors(t, NewValidator(ValidatorConfig{}).Validate(testValidationRuntime(), freeFormPayload{Name: "given", Metadata: metadata}, ValidateOptions{}))
}

func TestValidator_TruncatedStructFieldsKeepOneEntryPerFieldUnderTheFieldsPath(t *testing.T) {
    wrapper := &emptyMemberDepthWrapper{
        Items:   []emptyMemberDepthLeaf{{}},
        ItemMap: map[string]emptyMemberDepthLeaf{"key": {}},
    }

    for level := 1; level < 65; level++ {
        wrapper = &emptyMemberDepthWrapper{Inner: wrapper}
    }

    errors := requireValidationErrors(t, NewValidator(ValidatorConfig{MaxRenderedPathLength: bound.Of(1024)}).Validate(testValidationRuntime(), *wrapper, ValidateOptions{}))

    if 2 != len(errors) {
        t.Fatalf("expected one entry per truncated field, got %q", errors.Error())
    }

    expectedPrefix := strings.Repeat("inner.", 64)
    fields := map[string]bool{errors[0].Field(): true, errors[1].Field(): true}
    if false == fields[expectedPrefix+"items"] || false == fields[expectedPrefix+"itemMap"] {
        t.Fatalf("expected the entries under the fields' own paths, got %v", fields)
    }
}

type budgetElement struct {
    Name string `json:"name" validate:"notBlank"`
}

type budgetPayload struct {
    Items []budgetElement `json:"items"`
}

func TestValidator_AsManyErrorsAsTheBudgetHoldsAnswerEveryOneWithoutAClosingEntry(t *testing.T) {
    errors := requireValidationErrors(t, NewValidator(ValidatorConfig{}).Validate(testValidationRuntime(), budgetPayload{Items: make([]budgetElement, maxValidationErrors)}, ValidateOptions{}))

    if maxValidationErrors != len(errors) {
        t.Fatalf("expected %d entries, got %d", maxValidationErrors, len(errors))
    }

    for _, validationError := range errors {
        if ErrorLimitExceededCode == validationError.Code() {
            t.Fatalf("expected no closing entry for an answer within the budget")
        }
    }
}

func TestValidator_OneErrorPastTheBudgetClosesTheAnswerWithTheLimitEntry(t *testing.T) {
    errors := requireValidationErrors(t, NewValidator(ValidatorConfig{}).Validate(testValidationRuntime(), budgetPayload{Items: make([]budgetElement, maxValidationErrors+1)}, ValidateOptions{}))

    if maxValidationErrors+1 != len(errors) {
        t.Fatalf("expected %d entries, got %d", maxValidationErrors+1, len(errors))
    }

    for _, validationError := range errors[:maxValidationErrors] {
        if ConstraintNotBlankErrorIsBlank != validationError.Code() {
            t.Fatalf("expected the budget filled with the rule's errors, got %q", validationError.Code())
        }
    }

    closing := errors[maxValidationErrors]
    if "" != closing.Field() || ErrorLimitExceededCode != closing.Code() || "errorLimitExceeded" != closing.Code() {
        t.Fatalf("expected the closing entry at the root with its code, got %q under %q", closing.Code(), closing.Field())
    }

    if maxValidationErrors != closing.Context()["maxErrors"] {
        t.Fatalf("expected the closing entry to carry the budget, got %v", closing.Context())
    }
}

type alwaysFailingCountingConstraint struct {
    calls int
}

func (instance *alwaysFailingCountingConstraint) Validate(validationContext validationcontract.ValidationContext, value any) validationcontract.ValidationError {
    instance.calls++

    return NewValidationError(validationContext.Field, "always fails", "alwaysFails", nil)
}

func TestValidator_AFlatListOfFailingElementsStopsRunningRulesPastTheBudgetWithinTheAllocationCeiling(t *testing.T) {
    type element struct {
        Name string `json:"name" validate:"alwaysFailingCounting"`
    }
    type payload struct {
        Items []element `json:"items"`
    }

    body := []byte(`{"items":[{}` + strings.Repeat(`,{}`, 83332) + `]}`)

    target := payload{}
    if err := json.Unmarshal(body, &target); nil != err {
        t.Fatalf("unexpected decode error: %v", err)
    }

    counting := &alwaysFailingCountingConstraint{}
    validator := NewValidator(ValidatorConfig{})
    validator.RegisterConstraint("alwaysFailingCounting", counting)

    allocated, err := validationAllocation(validator, &target)
    errors := requireValidationErrors(t, err)

    t.Logf("body %d bytes, allocated %d bytes, ceiling %d bytes", len(body), allocated, hugeMapKeyAllocationCeiling*len(body))

    if uint64(hugeMapKeyAllocationCeiling*len(body)) < allocated {
        t.Fatalf("expected at most %d bytes allocated for a %d-byte body, got %d", hugeMapKeyAllocationCeiling*len(body), len(body), allocated)
    }

    if maxValidationErrors+1 != len(errors) {
        t.Fatalf("expected %d entries, got %d", maxValidationErrors+1, len(errors))
    }

    if maxValidationErrors+1 != counting.calls {
        t.Fatalf("expected the rule to run up to the first error past the budget, it ran %d times", counting.calls)
    }
}

func TestValidator_TheBudgetCountsTheErrorsOfEveryDoor(t *testing.T) {
    type element struct {
        Name  string `json:"name" validate:"notBlank"`
        Other string `json:"other" validate:"noSuchRule"`
    }
    type payload struct {
        Metadata map[string]any `json:"metadata"`
        Items    []element      `json:"items"`
    }

    errors := requireValidationErrors(t, NewValidator(ValidatorConfig{}).Validate(testValidationRuntime(), payload{
        Metadata: buildFreeFormNesting(65),
        Items:    make([]element, maxValidationErrors/2),
    }, ValidateOptions{}))

    if maxValidationErrors+1 != len(errors) {
        t.Fatalf("expected %d entries, got %d", maxValidationErrors+1, len(errors))
    }

    codes := map[string]int{}
    for _, validationError := range errors {
        codes[validationError.Code()]++
    }

    if 1 != codes[ErrorNestingDepthExceeded] || 0 == codes[ErrorUnknownRule] || 0 == codes[ConstraintNotBlankErrorIsBlank] || 1 != codes[ErrorLimitExceededCode] {
        t.Fatalf("expected the three doors and the closing entry, got %v", codes)
    }

    if ErrorLimitExceededCode != errors[maxValidationErrors].Code() {
        t.Fatalf("expected the closing entry last, got %q", errors[maxValidationErrors].Code())
    }
}

func TestBoundedPath_KeepsAPathWithinTheBoundWholeAndCutsALongerOneAtItsHead(t *testing.T) {
    atTheBound := strings.Repeat("a", maxRenderedPathLength-5) + ".name"
    if atTheBound != boundedPath(atTheBound, maxRenderedPathLength) {
        t.Fatalf("expected a path of exactly the bound spelled whole")
    }

    pastTheBound := "x" + atTheBound
    if truncatedPathMarker+atTheBound != boundedPath(pastTheBound, maxRenderedPathLength) {
        t.Fatalf("expected a path one byte past the bound cut at its head, got %q", boundedPath(pastTheBound, maxRenderedPathLength))
    }

    multiByte := strings.Repeat("é", maxRenderedPathLength/2) + "x"
    cut := boundedPath(multiByte, maxRenderedPathLength)
    if false == utf8.ValidString(cut) || truncatedPathMarker+strings.Repeat("é", maxRenderedPathLength/2-1)+"x" != cut {
        t.Fatalf("expected the cut on a rune boundary, got %q", cut)
    }
}

type deepPathLeaf struct {
    Name string `json:"name" validate:"notBlank"`
}

type deepPathPayload struct {
    Groups map[string]map[string]map[string]*deepPathLeaf `json:"groups"`
}

func TestValidator_APathLongerThanTheBoundIsCutAtItsHeadAndKeepsItsTail(t *testing.T) {
    sharedLeaf := &deepPathLeaf{}
    key := strings.Repeat("k", maxRenderedMapKeyLength)

    payload := deepPathPayload{
        Groups: map[string]map[string]map[string]*deepPathLeaf{
            key: {key: {key: sharedLeaf, key[:maxRenderedMapKeyLength-1] + "j": sharedLeaf}},
        },
    }

    errors := requireValidationErrors(t, NewValidator(ValidatorConfig{}).Validate(testValidationRuntime(), payload, ValidateOptions{}))
    if 2 != len(errors) {
        t.Fatalf("expected one entry per path to the shared leaf, got %d", len(errors))
    }

    for _, validationError := range errors {
        field := validationError.Field()

        if maxRenderedPathLength+len(truncatedPathMarker) != len(field) || false == strings.HasPrefix(field, truncatedPathMarker) || false == strings.HasSuffix(field, "].name") {
            t.Fatalf("expected the path cut at its head to %d bytes after the marker, got %d bytes: %q", maxRenderedPathLength, len(field), field)
        }
    }
}

type longMessageConstraint struct{}

func (instance *longMessageConstraint) Validate(validationContext validationcontract.ValidationContext, value any) validationcontract.ValidationError {
    return NewValidationError(validationContext.Field, strings.Repeat("m", 2048), "longMessage", nil)
}

func TestValidator_AnAnswerPastTheByteBudgetClosesWithTheSizeEntry(t *testing.T) {
    type element struct {
        Name string `json:"name" validate:"longMessage"`
    }

    type payload struct {
        Items []element `json:"items"`
    }

    validatorInstance := NewValidator(ValidatorConfig{})
    validatorInstance.RegisterConstraint("longMessage", &longMessageConstraint{})

    errors := requireValidationErrors(t, validatorInstance.Validate(testValidationRuntime(), payload{Items: make([]element, maxValidationErrors)}, ValidateOptions{}))

    spelled := 0
    for _, validationError := range errors[:len(errors)-1] {
        spelled = spelled + len(validationError.Field()) + len(validationError.Message())
    }

    closing := errors[len(errors)-1]
    if ErrorLimitExceededCode != closing.Code() || "validation stopped after the maximum size of the answer" != closing.Message() || maxValidationAnswerBytes != closing.Context()["maxAnswerBytes"] {
        t.Fatalf("expected the size entry closing the answer, got %q %q %v", closing.Code(), closing.Message(), closing.Context())
    }

    if maxValidationAnswerBytes < spelled || maxValidationErrors <= len(errors) {
        t.Fatalf("expected the answer under %d bytes and short of the count, got %d bytes in %d entries", maxValidationAnswerBytes, spelled, len(errors))
    }
}

type depthCutNode struct {
    Next *depthCutNode `json:"next"`
    Leaf string        `json:"leaf" validate:"notBlank"`
}

func depthCutChain(links int) *depthCutNode {
    head := &depthCutNode{Leaf: "x"}
    current := head

    for link := 1; link < links; link++ {
        current.Next = &depthCutNode{Leaf: "x"}
        current = current.Next
    }

    current.Next = &depthCutNode{}

    return head
}

func TestValidator_ADepthCutReachedThroughAStructFieldSpendsTheBudget(t *testing.T) {
    type payload struct {
        Items []*depthCutNode `json:"items"`
    }

    items := make([]*depthCutNode, maxValidationErrors+1)
    for index := range items {
        items[index] = depthCutChain(maxNestedValidationDepth)
    }

    errors := requireValidationErrors(t, NewValidator(ValidatorConfig{}).Validate(testValidationRuntime(), payload{Items: items}, ValidateOptions{}))

    if maxValidationErrors+1 != len(errors) || ErrorLimitExceededCode != errors[maxValidationErrors].Code() {
        t.Fatalf("expected the budget filled and closed, got %d entries ending in %q", len(errors), errors[len(errors)-1].Code())
    }

    if ErrorNestingDepthExceeded != errors[0].Code() {
        t.Fatalf("expected the budget spent by the depth cut, got %q", errors[0].Code())
    }
}

func TestValidator_AMalformedTagOnEveryElementSpendsTheBudget(t *testing.T) {
    type element struct {
        Name string `json:"name" validate:"notBlank("`
    }

    type payload struct {
        Items []element `json:"items"`
    }

    errors := requireValidationErrors(t, NewValidator(ValidatorConfig{}).Validate(testValidationRuntime(), payload{Items: make([]element, maxValidationErrors+1)}, ValidateOptions{}))

    if maxValidationErrors+1 != len(errors) || ErrorLimitExceededCode != errors[maxValidationErrors].Code() || ErrorInvalidRuleSyntax != errors[0].Code() {
        t.Fatalf("expected the budget filled by the malformed tag and closed, got %d entries, the first %q", len(errors), errors[0].Code())
    }
}

func TestValidator_AnAnswerRecalledFromTheMemoSpendsTheBudget(t *testing.T) {
    type payload struct {
        Items []*deepPathLeaf `json:"items"`
    }

    sharedLeaf := &deepPathLeaf{}
    items := make([]*deepPathLeaf, maxValidationErrors+1)
    for index := range items {
        items[index] = sharedLeaf
    }

    errors := requireValidationErrors(t, NewValidator(ValidatorConfig{}).Validate(testValidationRuntime(), payload{Items: items}, ValidateOptions{}))

    if maxValidationErrors+1 != len(errors) || ErrorLimitExceededCode != errors[maxValidationErrors].Code() {
        t.Fatalf("expected the budget filled by recalled answers and closed, got %d entries", len(errors))
    }
}

func TestNewValidator_AnAbsentLimitTakesTheDefault(t *testing.T) {
    expected := validationLimits{
        maxErrors:               1000,
        maxRenderedPathLength:   256,
        maxAnswerBytes:          512 << 10,
        maxNestingDepth:         64,
        maxRenderedMapKeyLength: 128,
    }

    if expected != NewValidator(ValidatorConfig{}).validationLimits() {
        t.Fatalf("expected absent limits to resolve to the defaults, got %+v", NewValidator(ValidatorConfig{}).validationLimits())
    }

    var zeroValidator Validator
    if expected != zeroValidator.validationLimits() {
        t.Fatalf("expected a zero-value validator to take the defaults")
    }
}

func TestNewValidator_RefusesAFieldOutsideItsRuleByName(t *testing.T) {
    cases := map[string]struct {
        config  ValidatorConfig
        message string
        field   string
    }{
        "max errors zero":                 {ValidatorConfig{MaxErrors: bound.Of(0)}, "the limit is below its minimum", "ValidatorConfig.MaxErrors"},
        "max errors unlimited":            {ValidatorConfig{MaxErrors: bound.UnlimitedCount()}, "the limit does not admit unlimited", "ValidatorConfig.MaxErrors"},
        "path length zero":                {ValidatorConfig{MaxRenderedPathLength: bound.Of(0)}, "the limit is below its minimum", "ValidatorConfig.MaxRenderedPathLength"},
        "path length unlimited":           {ValidatorConfig{MaxRenderedPathLength: bound.UnlimitedCount()}, "the limit does not admit unlimited", "ValidatorConfig.MaxRenderedPathLength"},
        "answer bytes negative":           {ValidatorConfig{MaxAnswerBytes: bound.Of(-1)}, "the limit is below its minimum", "ValidatorConfig.MaxAnswerBytes"},
        "answer bytes unlimited":          {ValidatorConfig{MaxAnswerBytes: bound.UnlimitedCount()}, "the limit does not admit unlimited", "ValidatorConfig.MaxAnswerBytes"},
        "nesting depth zero":              {ValidatorConfig{MaxNestingDepth: bound.Of(0)}, "the limit is below its minimum", "ValidatorConfig.MaxNestingDepth"},
        "nesting depth above the ceiling": {ValidatorConfig{MaxNestingDepth: bound.Of(10001)}, "the limit is above its maximum", "ValidatorConfig.MaxNestingDepth"},
        "nesting depth unlimited":         {ValidatorConfig{MaxNestingDepth: bound.UnlimitedCount()}, "the limit does not admit unlimited", "ValidatorConfig.MaxNestingDepth"},
        "map key length zero":             {ValidatorConfig{MaxRenderedMapKeyLength: bound.Of(0)}, "the limit is below its minimum", "ValidatorConfig.MaxRenderedMapKeyLength"},
        "map key length unlimited":        {ValidatorConfig{MaxRenderedMapKeyLength: bound.UnlimitedCount()}, "the limit does not admit unlimited", "ValidatorConfig.MaxRenderedMapKeyLength"},
    }

    for name, testCase := range cases {
        t.Run(name, func(t *testing.T) {
            testhelper.AssertPanicsWithError(t, func() {
                NewValidator(testCase.config)
            }, testCase.message)

            context := recoveredPanicContext(func() {
                NewValidator(testCase.config)
            })
            if testCase.field != context["field"] {
                t.Fatalf("expected the refusal to name %s, got %v", testCase.field, context)
            }
        })
    }
}

func TestNewValidator_AdmitsTheNestingDepthCeiling(t *testing.T) {
    if 10000 != NewValidator(ValidatorConfig{MaxNestingDepth: bound.Of(10000)}).validationLimits().maxNestingDepth {
        t.Fatalf("expected the ceiling itself admitted")
    }
}

func TestValidate_TheClosingEntryOfACutAnswerCarriesTheExportedCode(t *testing.T) {
    errors := requireValidationErrors(t, NewValidator(ValidatorConfig{MaxErrors: bound.Of(1)}).Validate(testValidationRuntime(), budgetPayload{Items: make([]budgetElement, 2)}, ValidateOptions{}))
    if 2 != len(errors) || ErrorLimitExceededCode != errors[1].Code() || "errorLimitExceeded" != errors[1].Code() {
        t.Fatalf("expected the closing entry to carry the exported code, got %d entries", len(errors))
    }
}

type budgetMapPayload struct {
    Entries map[string]budgetElement `json:"entries"`
}

func TestValidate_AMapCutByMaxErrorsKeepsTheSameEntriesInKeyOrderOnEveryCall(t *testing.T) {
    entries := make(map[string]budgetElement, 40)
    for index := 0; index < 40; index = index + 1 {
        entries[fmt.Sprintf("key%02d", index)] = budgetElement{}
    }

    validator := NewValidator(ValidatorConfig{MaxErrors: bound.Of(3)})

    for round := 0; round < 20; round = round + 1 {
        errors := requireValidationErrors(t, validator.Validate(testValidationRuntime(), budgetMapPayload{Entries: entries}, ValidateOptions{}))
        if 4 != len(errors) {
            t.Fatalf("expected three entries and the closing one, got %d", len(errors))
        }

        for index, expectedKey := range []string{"key00", "key01", "key02"} {
            expectedField := "entries[" + expectedKey + "].name"
            if expectedField != errors[index].Field() {
                t.Fatalf("round %d: expected entry %d at %q, got %q", round, index, expectedField, errors[index].Field())
            }
        }
    }
}

func TestNewValidator_AppliesEachConfiguredLimit(t *testing.T) {
    countErrors := requireValidationErrors(t, NewValidator(ValidatorConfig{MaxErrors: bound.Of(3)}).Validate(testValidationRuntime(), budgetPayload{Items: make([]budgetElement, 10)}, ValidateOptions{}))
    if 4 != len(countErrors) || ErrorLimitExceededCode != countErrors[3].Code() || 3 != countErrors[3].Context()["maxErrors"] {
        t.Fatalf("expected three entries and the closing one, got %d", len(countErrors))
    }

    pathErrors := requireValidationErrors(t, NewValidator(ValidatorConfig{MaxRenderedPathLength: bound.Of(8)}).Validate(testValidationRuntime(), budgetPayload{Items: make([]budgetElement, 1)}, ValidateOptions{}))
    if truncatedPathMarker+"[0].name" != pathErrors[0].Field() {
        t.Fatalf("expected the path cut to its last 8 bytes, got %q", pathErrors[0].Field())
    }

    entryBytes := len("items[0].name") + len(pathErrors[0].Message())
    byteErrors := requireValidationErrors(t, NewValidator(ValidatorConfig{MaxAnswerBytes: bound.Of(2 * entryBytes)}).Validate(testValidationRuntime(), budgetPayload{Items: make([]budgetElement, 5)}, ValidateOptions{}))
    if 3 != len(byteErrors) || "validation stopped after the maximum size of the answer" != byteErrors[2].Message() {
        t.Fatalf("expected two entries and the size entry, got %d", len(byteErrors))
    }

    shallowValidator := NewValidator(ValidatorConfig{MaxNestingDepth: bound.Of(16)})
    if errs := shallowValidator.Validate(testValidationRuntime(), freeFormPayload{Name: "given", Metadata: buildFreeFormNesting(16)}, ValidateOptions{}); nil != errs {
        t.Fatalf("expected 16 levels within a depth of 16, got %v", errs)
    }
    depthErrors := requireValidationErrors(t, shallowValidator.Validate(testValidationRuntime(), freeFormPayload{Name: "given", Metadata: buildFreeFormNesting(17)}, ValidateOptions{}))
    if 1 != len(depthErrors) || ErrorNestingDepthExceeded != depthErrors[0].Code() || 16 != depthErrors[0].Context()["maxDepth"] || "metadata"+strings.Repeat("[k]", 15) != depthErrors[0].Field() {
        t.Fatalf("expected 17 levels cut once at the configured depth of 16 under the map's path, got %v", depthErrors)
    }

    requireNoValidationErrors(t, shallowValidator.Validate(testValidationRuntime(), buildDeepValidationChain(17, "leaf"), ValidateOptions{}))
    chainErrors := requireValidationErrors(t, shallowValidator.Validate(testValidationRuntime(), buildDeepValidationChain(18, "leaf"), ValidateOptions{}))
    if 1 != len(chainErrors) || ErrorNestingDepthExceeded != chainErrors[0].Code() {
        t.Fatalf("expected an eighteen-level chain cut at the configured depth of 16, got %v", chainErrors)
    }

    type item struct {
        Name string `json:"name" validate:"notBlank"`
    }
    type payload struct {
        Groups map[string][]item `json:"groups"`
    }
    keyErrors := requireValidationErrors(t, NewValidator(ValidatorConfig{MaxRenderedMapKeyLength: bound.Of(4)}).Validate(testValidationRuntime(), &payload{Groups: map[string][]item{"abcdef": {{}}}}, ValidateOptions{}))
    if "groups[abcd"+truncatedMapKeyMarker+"][0].name" != keyErrors[0].Field() {
        t.Fatalf("expected the key cut at its first 4 bytes, got %q", keyErrors[0].Field())
    }
}

func TestValidator_AClientSizedAnswerOfDeepPathsStaysUnderTheByteCeiling(t *testing.T) {
    type payload struct {
        Groups map[string]map[string]map[string]map[string]map[string]*deepPathLeaf `json:"groups"`
    }

    key := strings.Repeat("k", maxRenderedMapKeyLength)
    leaves := make(map[string]*deepPathLeaf, maxValidationErrors+1)
    for index := 0; index <= maxValidationErrors; index++ {
        leaves[strconv.Itoa(10000+index)+key] = &deepPathLeaf{}
    }

    body := payload{Groups: map[string]map[string]map[string]map[string]map[string]*deepPathLeaf{key: {key: {key: {key: leaves}}}}}

    errors := requireValidationErrors(t, NewValidator(ValidatorConfig{}).Validate(testValidationRuntime(), body, ValidateOptions{}))

    spelled := 0
    for _, validationError := range errors {
        spelled = spelled + len(validationError.Field()) + len(validationError.Message())
    }

    t.Logf("%d entries spelling %d bytes", len(errors), spelled)

    if maxValidationErrors+1 != len(errors) || "validation stopped after the maximum number of errors" != errors[maxValidationErrors].Message() {
        t.Fatalf("expected the answer closed at the count, got %d entries ending in %q", len(errors), errors[len(errors)-1].Message())
    }

    if maxValidationErrors*(maxRenderedPathLength+len(truncatedPathMarker)+len(errors[0].Message()))+len(errors[maxValidationErrors].Message()) < spelled {
        t.Fatalf("expected at most %d bytes of path per entry, got %d bytes in all", maxRenderedPathLength+len(truncatedPathMarker), spelled)
    }
}

type recordingContextConstraint struct {
    seen []validationcontract.ValidationContext
}

func (instance *recordingContextConstraint) Validate(validationContext validationcontract.ValidationContext, value any) validationcontract.ValidationError {
    instance.seen = append(instance.seen, validationContext)

    return nil
}

type recordedOwnerItem struct {
    Name string `json:"name" validate:"recording"`
}

type recordedOwnerRoot struct {
    Title string              `json:"title" validate:"recording"`
    Items []recordedOwnerItem `json:"items"`
}

func TestValidate_AConstraintIsHandedTheRuntimeThePathAndTheImmediateOwner(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})
    recording := &recordingContextConstraint{}
    validatorInstance.RegisterConstraint("recording", recording)

    runtimeInstance := testValidationRuntime()
    root := &recordedOwnerRoot{Title: "t", Items: []recordedOwnerItem{{Name: "a"}, {Name: "b"}}}

    if validateErr := validatorInstance.Validate(runtimeInstance, root, ValidateOptions{}); nil != validateErr {
        t.Fatalf("unexpected validation error: %v", validateErr)
    }

    if 3 != len(recording.seen) {
        t.Fatalf("expected three constraint calls, got %d", len(recording.seen))
    }

    for _, seen := range recording.seen {
        if runtimeInstance != seen.Runtime {
            t.Fatalf("expected the runtime handed to Validate, got %v", seen.Runtime)
        }
    }

    if "title" != recording.seen[0].Field {
        t.Fatalf("expected the root field's path, got %q", recording.seen[0].Field)
    }

    if _, isRoot := recording.seen[0].Owner.(recordedOwnerRoot); false == isRoot {
        t.Fatalf("expected the root struct as a value to own its field, got %T", recording.seen[0].Owner)
    }

    if "items[1].name" != recording.seen[2].Field {
        t.Fatalf("expected the nested field's path, got %q", recording.seen[2].Field)
    }

    if owner, isItem := recording.seen[2].Owner.(recordedOwnerItem); false == isItem || "b" != owner.Name {
        t.Fatalf("expected the nested item, not the root, to own its field, got %#v", recording.seen[2].Owner)
    }
}

func TestValidate_RefusesANilRuntime(t *testing.T) {
    validateErr := NewValidator(ValidatorConfig{}).Validate(nil, testPayload{}, ValidateOptions{})

    var exceptionErr *exception.Error
    if nil == validateErr || false == strings.Contains(validateErr.Error(), "the runtime is nil or carries no context") {
        t.Fatalf("expected the nil runtime refused, got %v", validateErr)
    }

    if exceptionValue, isException := validateErr.(*exception.Error); true == isException {
        exceptionErr = exceptionValue
    }

    if nil == exceptionErr || "runtimeInstance" != exceptionErr.Context()["argument"] {
        t.Fatalf("expected the refusal to name runtimeInstance, got %v", validateErr)
    }
}

func TestNewValidator_TheRegisteredParameterizedTemplatesCarryNoBound(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})

    if 0 != validatorInstance.constraints[ConstraintMinLength].(*MinLength).min || 0 != validatorInstance.constraints[ConstraintMaxLength].(*MaxLength).max {
        t.Fatalf("expected the length templates to carry no bound")
    }

    if "" != validatorInstance.constraints[ConstraintRegex].(*Regex).Pattern() {
        t.Fatalf("expected the regex template to carry no pattern")
    }

    if 0 != validatorInstance.constraints[ConstraintGreaterThan].(*GreaterThan).min || 0 != validatorInstance.constraints[ConstraintLessThan].(*LessThan).max {
        t.Fatalf("expected the comparison templates to carry no bound")
    }
}

type verifyTypeUnknownRulePayload struct {
    Name string `json:"name" validate:"notBlank,noSuchRule"`
}

type verifyTypeParameterizedWithoutParametersPayload struct {
    Name string `json:"name" validate:"min"`
}

type verifyTypeParametersOnAPlainRulePayload struct {
    Email string `json:"email" validate:"email=strict"`
}

type verifyTypeBrokenPatternPayload struct {
    Code string `json:"code" validate:"regex=^[a$"`
}

type verifyTypeSortedPayload struct {
    Zeta  string `json:"zeta" validate:"noSuchRule"`
    Alpha string `json:"alpha" validate:"min"`
    Mu    string `json:"mu" validate:"regex=^[a$"`
}

type verifyTypeLeaf struct {
    Value string `json:"value" validate:"noSuchRule"`
}

type verifyTypeSequenceLeaf struct {
    Value string `json:"value" validate:"noSuchRule"`
}

type verifyTypeMapLeaf struct {
    Value string `json:"value" validate:"noSuchRule"`
}

type verifyTypePromoted struct {
    Promoted string `json:"promoted" validate:"noSuchRule"`
}

type VerifyTypeTaggedEmbed struct{}

type verifyTypeSoundPayload struct {
    Code  string   `json:"code" validate:"notBlank,regex=^[a-z]+$"`
    Name  string   `json:"name" validate:"min=2,max(value=8)"`
    Codes []string `json:"codes" validate:"notEmpty"`
}

type verifyTypeNestedPayload struct {
    verifyTypePromoted
    VerifyTypeTaggedEmbed `validate:"noSuchRule"`
    Pointer               *verifyTypeLeaf              `json:"pointer"`
    Sequence              []verifyTypeSequenceLeaf     `json:"sequence"`
    Mapped                map[string]verifyTypeMapLeaf `json:"mapped"`
}

type verifyTypeNode struct {
    Name     string                     `json:"name" validate:"noSuchRule"`
    Next     *verifyTypeNode            `json:"next"`
    Children []verifyTypeNode           `json:"children"`
    Index    map[string]*verifyTypeNode `json:"index"`
}

type verifyTypeAmbiguousLeft struct {
    Shared string `validate:"noSuchRule"`
}

type verifyTypeAmbiguousRight struct {
    Shared string `validate:"noSuchRule"`
}

type verifyTypeSkippedPayload struct {
    verifyTypeAmbiguousLeft
    verifyTypeAmbiguousRight
    hidden  string `validate:"noSuchRule"`
    Omitted string `json:"-" validate:"noSuchRule"`
    Skipped string `json:"skipped" validate:"-"`
    Padded  string `json:"padded" validate:" - "`
}

type verifyTypeInterfacePayload struct {
    Held any `json:"held"`
}

type verifyTypeMapKey struct {
    Key string `validate:"noSuchRule"`
}

type verifyTypeMapKeyPayload struct {
    Mapped map[verifyTypeMapKey]string `json:"mapped"`
}

func requireSingleFault(t *testing.T, err error, field string, rule string, code string) {
    t.Helper()

    faults := verifiedTypeFaults(t, err)
    if 1 != len(faults) {
        t.Fatalf("expected one fault, got %#v", faults)
    }

    if field != faults[0]["field"] || rule != faults[0]["rule"] || code != faults[0]["code"] {
        t.Fatalf("expected the fault field=%q rule=%q code=%q, got %#v", field, rule, code, faults[0])
    }
}

func TestValidatorVerifyType_SoundType_Passes(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})

    if verifyErr := validatorInstance.VerifyType(reflect.TypeFor[testPayload]()); nil != verifyErr {
        t.Fatalf("expected a sound type to pass, got %v", verifyErr)
    }

    if verifyErr := validatorInstance.VerifyType(reflect.TypeFor[verifyTypeSoundPayload]()); nil != verifyErr {
        t.Fatalf("expected a sound pattern and sound parameters to pass, got %v", verifyErr)
    }

    if verifyErr := validatorInstance.VerifyType(nil); nil != verifyErr {
        t.Fatalf("expected no type to pass, got %v", verifyErr)
    }
}

func TestValidatorVerifyType_UnknownRule_Refused(t *testing.T) {
    verifyErr := NewValidator(ValidatorConfig{}).VerifyType(reflect.TypeFor[verifyTypeUnknownRulePayload]())

    requireSingleFault(t, verifyErr, "name", "noSuchRule", ErrorUnknownRule)
}

func TestValidatorVerifyType_UnreadableTag_Refused(t *testing.T) {
    verifyErr := NewValidator(ValidatorConfig{}).VerifyType(reflect.TypeFor[payloadWithInvalidTag]())

    requireSingleFault(t, verifyErr, "Name", "", ErrorInvalidRuleSyntax)
}

func TestValidatorVerifyType_ParameterizedRuleWithoutParameters_Refused(t *testing.T) {
    verifyErr := NewValidator(ValidatorConfig{}).VerifyType(reflect.TypeFor[verifyTypeParameterizedWithoutParametersPayload]())

    requireSingleFault(t, verifyErr, "name", ConstraintMinLength, ErrorInvalidRuleSyntax)
}

func TestValidatorVerifyType_ParametersOnARuleThatTakesNone_Refused(t *testing.T) {
    verifyErr := NewValidator(ValidatorConfig{}).VerifyType(reflect.TypeFor[verifyTypeParametersOnAPlainRulePayload]())

    requireSingleFault(t, verifyErr, "email", ConstraintEmail, ErrorInvalidRuleSyntax)
}

func TestValidatorVerifyType_PatternThatDoesNotCompile_Refused(t *testing.T) {
    verifyErr := NewValidator(ValidatorConfig{}).VerifyType(reflect.TypeFor[verifyTypeBrokenPatternPayload]())

    requireSingleFault(t, verifyErr, "code", ConstraintRegex, ConstraintRegexErrorInvalidPattern)
}

func TestValidatorVerifyType_ReportsEveryFaultSorted(t *testing.T) {
    faults := verifiedTypeFaults(t, NewValidator(ValidatorConfig{}).VerifyType(reflect.TypeFor[verifyTypeSortedPayload]()))

    fields := make([]string, 0, len(faults))
    for _, fault := range faults {
        fields = append(fields, fault["field"].(string))
    }

    if "alpha,mu,zeta" != strings.Join(fields, ",") {
        t.Fatalf("expected every fault sorted by field, got %v", fields)
    }
}

func TestValidatorVerifyType_ReportsAtMostFiftyFaultsAndTheirCount(t *testing.T) {
    structFields := make([]reflect.StructField, 0, 51)
    for index := 0; index < 51; index++ {
        structFields = append(structFields, reflect.StructField{
            Name: fmt.Sprintf("Field%02d", index),
            Type: reflect.TypeFor[string](),
            Tag:  `validate:"noSuchRule"`,
        })
    }

    verifyErr := NewValidator(ValidatorConfig{}).VerifyType(reflect.StructOf(structFields))

    faults := verifiedTypeFaults(t, verifyErr)
    if 50 != len(faults) {
        t.Fatalf("expected 50 faults listed, got %d", len(faults))
    }

    var exceptionErr *exception.Error
    if false == errors.As(verifyErr, &exceptionErr) || 51 != exceptionErr.Context()["faultCount"] {
        t.Fatalf("expected the count of every fault, got %#v", exceptionErr)
    }
}

func TestValidatorVerifyType_FollowsPointersSequencesMapValuesAndEmbeds(t *testing.T) {
    faults := verifiedTypeFaults(t, NewValidator(ValidatorConfig{}).VerifyType(reflect.TypeFor[*verifyTypeNestedPayload]()))

    fields := make([]string, 0, len(faults))
    for _, fault := range faults {
        fields = append(fields, fault["field"].(string))
    }

    if "VerifyTypeTaggedEmbed,mapped[].value,pointer.value,promoted,sequence[].value" != strings.Join(fields, ",") {
        t.Fatalf("expected a fault under the pointer, the sequence, the map value, the embed and the embed's own tag, got %v", fields)
    }
}

func TestValidatorVerifyType_SelfReferencingType_Ends(t *testing.T) {
    verifyErr := NewValidator(ValidatorConfig{}).VerifyType(reflect.TypeFor[verifyTypeNode]())

    requireSingleFault(t, verifyErr, "name", "noSuchRule", ErrorUnknownRule)
}

func TestValidatorVerifyType_SkipsWhatValidateSkips(t *testing.T) {
    if verifyErr := NewValidator(ValidatorConfig{}).VerifyType(reflect.TypeFor[verifyTypeSkippedPayload]()); nil != verifyErr {
        t.Fatalf("expected an unexported, json-omitted, skip-marked and ambiguous field to be skipped, got %v", verifyErr)
    }
}

func TestValidatorVerifyType_InterfaceMember_NotFollowed(t *testing.T) {
    if verifyErr := NewValidator(ValidatorConfig{}).VerifyType(reflect.TypeFor[verifyTypeInterfacePayload]()); nil != verifyErr {
        t.Fatalf("expected an interface member not to be followed, got %v", verifyErr)
    }
}

func TestValidatorVerifyType_CustomConstraintRegisteredBefore_Known(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})
    validatorInstance.RegisterConstraint("my_custom", &customConstraint{})

    if verifyErr := validatorInstance.VerifyType(reflect.TypeFor[customPayload]()); nil != verifyErr {
        t.Fatalf("expected a constraint registered before the call to be known, got %v", verifyErr)
    }
}

func TestValidatorVerifyType_RegisteredAfter_Unknown(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})

    verifyErr := validatorInstance.VerifyType(reflect.TypeFor[customPayload]())

    validatorInstance.RegisterConstraint("my_custom", &customConstraint{})

    requireSingleFault(t, verifyErr, "code", "my_custom", ErrorUnknownRule)
}

func TestValidatorVerifyType_AgreesWithValidate(t *testing.T) {
    rows := []struct {
        name           string
        value          any
        leftToTheValue bool
        onlyNullPasses bool
    }{
        {name: "sound", value: testPayload{Email: "a@example.com", Name: "abcd"}},
        {name: "sound pattern", value: verifyTypeSoundPayload{Code: "abc", Name: "abc", Codes: []string{"a"}}},
        {name: "unknown rule", value: verifyTypeUnknownRulePayload{Name: "x"}},
        {name: "unreadable tag", value: payloadWithInvalidTag{Name: "x"}},
        {name: "parameterized without parameters", value: verifyTypeParameterizedWithoutParametersPayload{Name: "x"}},
        {name: "parameters on a plain rule", value: verifyTypeParametersOnAPlainRulePayload{Email: "a@example.com"}},
        {name: "pattern that does not compile", value: verifyTypeBrokenPatternPayload{Code: "x"}},
        {name: "nested", value: &verifyTypeNestedPayload{
            Pointer:  &verifyTypeLeaf{},
            Sequence: []verifyTypeSequenceLeaf{{}},
            Mapped:   map[string]verifyTypeMapLeaf{"key": {}},
        }},
        {name: "skipped", value: verifyTypeSkippedPayload{}},
        {name: "interface member", value: verifyTypeInterfacePayload{Held: verifyTypeLeaf{Value: "x"}}, leftToTheValue: true},
        {name: "map key", value: verifyTypeMapKeyPayload{Mapped: map[verifyTypeMapKey]string{{Key: "x"}: "y"}}},
        {name: "self reference", value: verifyTypeNode{Next: &verifyTypeNode{}}},
        {name: "rule the type cannot pass", value: struct {
            At *time.Time `validate:"notBlank"`
        }{At: &time.Time{}}},
        {name: "rule only null passes", value: struct {
            Count *int `validate:"max=5"`
        }{}, onlyNullPasses: true},
    }

    for _, row := range rows {
        t.Run(row.name, func(t *testing.T) {
            validatorInstance := NewValidator(ValidatorConfig{})

            refused := nil != validatorInstance.VerifyType(reflect.TypeOf(row.value))

            wiringError := false
            if validationErrors, isCollection := validatorInstance.Validate(testValidationRuntime(), row.value, ValidateOptions{}).(ValidationErrors); true == isCollection {
                wiringError = validationErrors.HasRuleWiringError()
            }

            if true == row.leftToTheValue {
                if true == refused || false == wiringError {
                    t.Fatalf("expected the member to be left to the value, refused=%v wiring=%v", refused, wiringError)
                }

                return
            }

            if true == row.onlyNullPasses {
                if false == refused || true == wiringError {
                    t.Fatalf("expected the type refused and its null passed, refused=%v wiring=%v", refused, wiringError)
                }

                return
            }

            if refused != wiringError {
                t.Fatalf("expected VerifyType to refuse exactly where Validate answers a wiring error, refused=%v wiring=%v", refused, wiringError)
            }
        })
    }
}

type zeroValueValidatorProbe struct {
    Email string `validate:"email"`
    Code  string `validate:"probeCode"`
}

type probeCodeConstraint struct{}

func (instance *probeCodeConstraint) Validate(validationContext validationcontract.ValidationContext, value any) validationcontract.ValidationError {
    if "ok" == value {
        return nil
    }

    return NewValidationError(validationContext.Field, "code refused", "probeCode", nil)
}

func TestValidator_AZeroValueRegistersAndValidatesWithTheFrameworksConstraints(t *testing.T) {
    var validator Validator

    validator.RegisterConstraint("probeCode", &probeCodeConstraint{})

    if validationErr := validator.Validate(testValidationRuntime(), zeroValueValidatorProbe{Email: "a@example.com", Code: "ok"}, ValidateOptions{}); nil != validationErr {
        t.Fatalf("expected a valid value admitted, got %v", validationErr)
    }

    if validationErr := validator.Validate(testValidationRuntime(), zeroValueValidatorProbe{Email: "not an email", Code: "no"}, ValidateOptions{}); nil == validationErr {
        t.Fatalf("expected the framework's email and the registered constraint enforced")
    }
}

func TestValidator_AZeroValueRefusesAFrameworkNameAndStaysUsable(t *testing.T) {
    var validator Validator

    recoveredValue := func() (recoveredValue any) {
        defer func() { recoveredValue = recover() }()

        validator.RegisterConstraint(ConstraintEmail, &Email{})

        return nil
    }()

    if recoveredErr, isError := recoveredValue.(error); false == isError || "constraint already registered" != recoveredErr.Error() {
        t.Fatalf("expected the framework's email refused as already registered, got %v", recoveredValue)
    }

    validated := make(chan error, 1)
    go func() {
        validated <- validator.Validate(testValidationRuntime(), zeroValueValidatorProbe{Email: "a@example.com", Code: "ok"}, ValidateOptions{})
    }()

    select {
    case validationErr := <-validated:
        if nil == validationErr {
            t.Fatalf("expected the unknown probeCode rule refused")
        }
    case <-time.After(5 * time.Second):
        t.Fatalf("expected the registry usable after the refusal, the validation is blocked")
    }
}

func TestValidator_OneLevelOfABodyDecodedIntoAnInterfaceCostsOneLevelOfDepth(t *testing.T) {
    type payload struct {
        Body any `json:"body"`
    }

    for levels, cut := range map[int]bool{64: false, 65: true} {
        document := `{"body":` + strings.Repeat(`{"k":`, levels-1) + `{"leaf":"value"}` + strings.Repeat(`}`, levels-1) + `}`

        target := payload{}
        if err := json.Unmarshal([]byte(document), &target); nil != err {
            t.Fatalf("unexpected decode error: %v", err)
        }

        errs := NewValidator(ValidatorConfig{}).Validate(testValidationRuntime(), &target, ValidateOptions{})
        if false == cut {
            if nil != errs {
                t.Fatalf("expected %d json levels within the default depth of 64, got %v", levels, errs)
            }

            continue
        }

        validationErrors := requireValidationErrors(t, errs)
        if 1 != len(validationErrors) || ErrorNestingDepthExceeded != validationErrors[0].Code() {
            t.Fatalf("expected %d json levels cut once, got %q", levels, validationErrors.Error())
        }
    }
}

func TestValidator_AChainOfIndirectionsStillReachesTheCut(t *testing.T) {
    var value any = interfaceMemberLeaf{}
    for link := 0; link < 100; link++ {
        holder := value
        value = &holder
    }

    validationErrors := requireValidationErrors(t, NewValidator(ValidatorConfig{}).Validate(testValidationRuntime(), value, ValidateOptions{}))
    if 1 != len(validationErrors) || ErrorNestingDepthExceeded != validationErrors[0].Code() {
        t.Fatalf("expected a chain of 100 pointers to interfaces cut at the depth, got %q", validationErrors.Error())
    }
}

func TestValidator_EachLinkOfAPointerToInterfaceChainCostsTwoLevels(t *testing.T) {
    for links, expectedCode := range map[int]string{32: ConstraintNotBlankErrorIsBlank, 33: ErrorNestingDepthExceeded} {
        var value any = interfaceMemberLeaf{}
        for link := 0; link < links; link++ {
            holder := value
            value = &holder
        }

        validationErrors := requireValidationErrors(t, NewValidator(ValidatorConfig{}).Validate(testValidationRuntime(), value, ValidateOptions{}))
        if 1 != len(validationErrors) || expectedCode != validationErrors[0].Code() {
            t.Fatalf("expected %d links of *any answered %s under the default 64 levels, got %q", links, expectedCode, validationErrors.Error())
        }
    }
}

type testRenderCountingMapKey struct {
    name string
}

var testRenderCountingMapKeyRenders atomic.Int64

func (instance testRenderCountingMapKey) String() string {
    testRenderCountingMapKeyRenders.Add(1)

    return instance.name
}

func TestValidator_AMapOfScalarValuesIsNotWalkedEntryByEntry(t *testing.T) {
    validator := NewValidator(ValidatorConfig{})

    type labelHolder struct {
        Name   string                              `json:"name" validate:"notBlank"`
        Labels map[testRenderCountingMapKey]string `json:"labels"`
    }

    testRenderCountingMapKeyRenders.Store(0)

    validateErr := validator.Validate(testValidationRuntime(), labelHolder{
        Name:   "named",
        Labels: map[testRenderCountingMapKey]string{{name: "a"}: "1", {name: "b"}: "2", {name: "c"}: "3"},
    }, ValidateOptions{})
    if nil != validateErr {
        t.Fatalf("unexpected error: %v", validateErr)
    }

    if renders := testRenderCountingMapKeyRenders.Load(); 0 != renders {
        t.Fatalf("expected the scalar map not to be sorted or walked, its keys rendered %d times", renders)
    }
}

func TestValidator_AMapEntryUnderANaNKeyIsValidated(t *testing.T) {
    type item struct {
        Name string `json:"name" validate:"notBlank"`
    }
    type payload struct {
        Items map[float64]item `json:"items"`
    }

    target := payload{Items: map[float64]item{math.NaN(): {}, 1: {Name: "kept"}}}

    errors := requireValidationErrors(t, NewValidator(ValidatorConfig{}).Validate(testValidationRuntime(), &target, ValidateOptions{}))
    if 1 != len(errors) {
        t.Fatalf("expected the blank name under the NaN key refused, got %v", errors)
    }
}

type verifyTypeUnknownParameterPayloads struct {
    MinLength   string `json:"minLength" validate:"min(value=3,max=9)"`
    MaxLength   string `json:"maxLength" validate:"max(value=9,min=1)"`
    GreaterThan int    `json:"greaterThan" validate:"greaterThan(value=1,inclusive=true)"`
    LessThan    int    `json:"lessThan" validate:"lessThan(value=9,strict=true)"`
    Regex       string `json:"regex" validate:"regex(pattern=^a$,flags=i)"`
    RegexTwice  string `json:"regexTwice" validate:"regex(pattern=^a$,value=^b$)"`
}

func TestValidatorVerifyType_AParameterTheRuleDoesNotRead_Refused(t *testing.T) {
    faults := verifiedTypeFaults(t, NewValidator(ValidatorConfig{}).VerifyType(reflect.TypeFor[verifyTypeUnknownParameterPayloads]()))

    if 6 != len(faults) {
        t.Fatalf("expected each rule given a parameter it does not read refused, got %#v", faults)
    }

    for _, fault := range faults {
        if ErrorInvalidRuleSyntax != fault["code"] {
            t.Fatalf("expected the refusal coded %s, got %#v", ErrorInvalidRuleSyntax, fault)
        }
    }
}

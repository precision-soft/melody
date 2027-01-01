package validation

import (
    "fmt"
    "math"
    "reflect"
    "strings"
    "testing"
    "time"
    "unsafe"

    validationcontract "github.com/precision-soft/melody/v4/validation/contract"
)

type ruleTypeNamedString string

type ruleTypeNamedByte uint8

type ruleTypeSelfPointer *ruleTypeSelfPointer

type ruleTypeEmbeddingConstraint struct {
    NotBlank
}

func (instance *ruleTypeEmbeddingConstraint) Validate(validationContext validationcontract.ValidationContext, value any) validationcontract.ValidationError {
    return nil
}

type ruleTypePassingConstraint struct{}

func (instance *ruleTypePassingConstraint) Validate(validationContext validationcontract.ValidationContext, value any) validationcontract.ValidationError {
    return nil
}

func ruleTypeStruct(fieldType reflect.Type, tag string) reflect.Type {
    return reflect.StructOf([]reflect.StructField{{
        Name: "Value",
        Type: fieldType,
        Tag:  reflect.StructTag(`json:"value" validate:"` + tag + `"`),
    }})
}

/* ruleTypeAnswer validates one value under one tag and answers its field error, nil when it passes. */
func ruleTypeAnswer(t *testing.T, validatorInstance *Validator, tag string, value reflect.Value) validationcontract.ValidationError {
    t.Helper()

    holder := reflect.New(ruleTypeStruct(value.Type(), tag)).Elem()
    holder.Field(0).Set(value)

    validateErr := validatorInstance.Validate(testValidationRuntime(), holder.Interface(), ValidateOptions{})
    if nil == validateErr {
        return nil
    }

    validationErrors, isCollection := validateErr.(ValidationErrors)
    if false == isCollection || 0 == len(validationErrors) {
        t.Fatalf("expected validation errors, got %#v", validateErr)
    }

    return validationErrors[0]
}

func ruleTypePointerTo(value reflect.Value) reflect.Value {
    pointer := reflect.New(value.Type())
    pointer.Elem().Set(value)

    return pointer
}

func TestValidatorVerifyType_RuleTheTypeCannotPass_Refused(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})

    rows := []struct {
        fieldType reflect.Type
        tag       string
        cause     string
    }{
        {reflect.TypeFor[time.Time](), "notBlank", "the rule reads a string and the field is time.Time"},
        {reflect.TypeFor[*time.Time](), "notBlank", "the rule reads a string and the field is *time.Time"},
        {reflect.TypeFor[int](), "max=5", "the rule reads a string and the field is int"},
        {reflect.TypeFor[*int](), "max=5", "the rule reads a string and the field is *int: only null passes"},
        {reflect.TypeFor[int](), "notEmpty", "the rule reads a string, an array, a slice or a map and the field is int"},
        {reflect.TypeFor[[0]string](), "notEmpty", "the rule refuses an empty value and the field is [0]string, which holds no element"},
        {reflect.TypeFor[string](), "greaterThan=1", "the rule reads a number and the field is string"},
        {reflect.TypeFor[uint8](), "greaterThan=255", "no uint8 is greater than 255"},
        {reflect.TypeFor[*uint32](), "lessThan=0", "no uint32 (*uint32) is less than 0"},
        {reflect.TypeFor[ruleTypeNamedByte](), "lessThan=0", "no uint8 (validation.ruleTypeNamedByte) is less than 0"},
    }

    for _, row := range rows {
        verifyErr := validatorInstance.VerifyType(ruleTypeStruct(row.fieldType, row.tag))

        rule, _, _ := strings.Cut(row.tag, "=")
        requireSingleFault(t, verifyErr, "value", rule, "ruleTypeMismatch")

        if fault := verifiedTypeFaults(t, verifyErr)[0]; row.cause != fault["cause"] || row.tag != fault["tag"] {
            t.Fatalf("%s on %s: expected the cause %q, got %#v", row.tag, row.fieldType, row.cause, fault)
        }
    }
}

func TestValidatorVerifyType_TypeMatrixAgreesWithValidate(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})

    tags := []string{
        "notBlank", "email", "min=1", "max=5", "regex=^a$", "numeric", "alpha", "alphanumeric",
        "notEmpty", "greaterThan=0", "lessThan=10",
    }

    /* each kind lists a passing value for every rule the kind can pass */
    samples := [][]any{
        {"a", "1", "a@b.co"},
        {ruleTypeNamedString("a"), ruleTypeNamedString("1"), ruleTypeNamedString("a@b.co")},
        {0, 5}, {int8(0), int8(5)}, {int16(5)}, {int32(5)}, {int64(5)},
        {uint(5)}, {uint8(5)}, {uint16(5)}, {uint32(5)}, {uint64(5)}, {uintptr(5)},
        {float32(5)}, {float64(5)},
        {false, true}, {complex64(1)}, {complex128(1)},
        {[]byte("a")}, {[]string{"a"}}, {map[string]string{"a": "a"}},
        {[1]string{"a"}}, {[0]string{}},
        {time.Now()}, {struct{ Name string }{"a"}},
        {make(chan int)}, {func() {}}, {unsafe.Pointer(new(int))},
    }

    for _, tag := range tags {
        for _, values := range samples {
            for pointers := 0; pointers <= 2; pointers++ {
                somePasses := false
                var fieldType reflect.Type

                for _, value := range values {
                    sample := reflect.ValueOf(value)
                    for hop := 0; hop < pointers; hop++ {
                        sample = ruleTypePointerTo(sample)
                    }
                    fieldType = sample.Type()

                    answer := ruleTypeAnswer(t, validatorInstance, tag, sample)
                    somePasses = true == somePasses || nil == answer
                }

                if refused := nil != validatorInstance.VerifyType(ruleTypeStruct(fieldType, tag)); refused == somePasses {
                    t.Errorf("%s on %s: refused=%v while a value passes=%v", tag, fieldType, refused, somePasses)
                }
            }
        }
    }
}

func TestValidatorVerifyType_BoundOutsideTheIntegerType_Refused(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})

    rows := []struct {
        lowest  any
        highest any
        tag     string
        refused bool
    }{
        {int8(math.MinInt8), int8(math.MaxInt8), "greaterThan=126", false},
        {int8(math.MinInt8), int8(math.MaxInt8), "greaterThan=127", true},
        {int8(math.MinInt8), int8(math.MaxInt8), "greaterThan=1000", true},
        {int8(math.MinInt8), int8(math.MaxInt8), "lessThan=-127", false},
        {int8(math.MinInt8), int8(math.MaxInt8), "lessThan=-128", true},
        {int64(math.MinInt64), int64(math.MaxInt64), "greaterThan=9223372036854775806", false},
        {int64(math.MinInt64), int64(math.MaxInt64), "greaterThan=9223372036854775807", true},
        {int64(math.MinInt64), int64(math.MaxInt64), "lessThan=-9223372036854775807", false},
        {int64(math.MinInt64), int64(math.MaxInt64), "lessThan=-9223372036854775808", true},
        {uint8(0), uint8(math.MaxUint8), "greaterThan=254", false},
        {uint8(0), uint8(math.MaxUint8), "greaterThan=255", true},
        {uint8(0), uint8(math.MaxUint8), "greaterThan=-1", false},
        {uint(0), uint(math.MaxUint), "lessThan=1", false},
        {uint(0), uint(math.MaxUint), "lessThan=0", true},
        {uint(0), uint(math.MaxUint), "lessThan=-5", true},
        {uint64(0), uint64(math.MaxUint64), "greaterThan=9223372036854775807", false},
        {-math.MaxFloat32, math.MaxFloat32, "greaterThan=9223372036854775807", false},
        {-math.MaxFloat32, math.MaxFloat32, "lessThan=-9223372036854775808", false},
    }

    for _, row := range rows {
        passes := nil == ruleTypeAnswer(t, validatorInstance, row.tag, reflect.ValueOf(row.lowest)) ||
            nil == ruleTypeAnswer(t, validatorInstance, row.tag, reflect.ValueOf(row.highest))
        refused := nil != validatorInstance.VerifyType(ruleTypeStruct(reflect.TypeOf(row.lowest), row.tag))

        if row.refused != refused || refused == passes {
            t.Errorf("%s on %T: expected refused=%v, got refused=%v while an end of the range passes=%v", row.tag, row.lowest, row.refused, refused, passes)
        }
    }
}

func TestValidatorVerifyType_TypeOnlyTheValueCanJudge_Passes(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})
    validatorInstance.RegisterConstraint("required", &NotBlank{})
    validatorInstance.RegisterConstraint("embedding", &ruleTypeEmbeddingConstraint{})
    validatorInstance.RegisterConstraint("passing", &ruleTypePassingConstraint{})

    rows := []struct {
        fieldType reflect.Type
        tag       string
    }{
        {reflect.TypeFor[any](), "notBlank"},
        {reflect.TypeFor[*any](), "notBlank"},
        {reflect.TypeFor[fmt.Stringer](), "greaterThan=1"},
        {reflect.TypeFor[ruleTypeSelfPointer](), "notBlank"},
        {reflect.TypeFor[int](), "embedding"},
        {reflect.TypeFor[int](), "passing"},
        {reflect.TypeFor[int](), "-"},
    }

    for _, row := range rows {
        if verifyErr := validatorInstance.VerifyType(ruleTypeStruct(row.fieldType, row.tag)); nil != verifyErr {
            t.Errorf("%s on %s: expected the type left to its value, got %v", row.tag, row.fieldType, verifyErr)
        }
    }

    requireSingleFault(t, validatorInstance.VerifyType(ruleTypeStruct(reflect.TypeFor[int](), "required")), "value", "required", ErrorRuleTypeMismatch)
}

func TestValidatorVerifyType_RuleAlreadyRefused_KeepsItsOwnFault(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})

    for tag, code := range map[string]string{
        "regex=^[a$": ConstraintRegexErrorInvalidPattern,
        "noSuchRule": ErrorUnknownRule,
        "email=x":    ErrorInvalidRuleSyntax,
    } {
        rule, _, _ := strings.Cut(tag, "=")
        requireSingleFault(t, validatorInstance.VerifyType(ruleTypeStruct(reflect.TypeFor[int](), tag)), "value", rule, code)
    }
}

func TestValidatorValidate_ABrokenPatternOnANonStringField_IsCodedAsTheBootCodesIt(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})

    requireSingleFault(t, validatorInstance.VerifyType(ruleTypeStruct(reflect.TypeFor[int](), "regex=^[a$")), "value", "regex", ConstraintRegexErrorInvalidPattern)

    if answer := ruleTypeAnswer(t, validatorInstance, "regex=^[a$", reflect.ValueOf(5)); nil == answer || ConstraintRegexErrorInvalidPattern != answer.Code() {
        t.Fatalf("expected the broken pattern blamed, got %#v", answer)
    }
}

type ruleTypeLeaf struct {
    At time.Time `json:"at" validate:"notBlank"`
}

type ruleTypeMapLeaf struct {
    At time.Time `json:"at" validate:"notBlank"`
}

type ruleTypePointerLeaf struct {
    At time.Time `json:"at" validate:"notBlank"`
}

type ruleTypePromoted struct {
    Promoted int `json:"promoted" validate:"max=5"`
}

type RuleTypeTaggedEmbed struct{}

type ruleTypeNestedPayload struct {
    ruleTypePromoted
    RuleTypeTaggedEmbed `validate:"notBlank"`
    Items               []ruleTypeLeaf             `json:"items"`
    Mapped              map[string]ruleTypeMapLeaf `json:"mapped"`
    Pointer             *ruleTypePointerLeaf       `json:"pointer"`
}

func TestValidatorVerifyType_TypeFaultNamedUnderItsPath(t *testing.T) {
    faults := verifiedTypeFaults(t, NewValidator(ValidatorConfig{}).VerifyType(reflect.TypeFor[ruleTypeNestedPayload]()))

    fields := make([]string, 0, len(faults))
    for _, fault := range faults {
        if ErrorRuleTypeMismatch != fault["code"] {
            t.Fatalf("expected every fault a type mismatch, got %#v", fault)
        }

        fields = append(fields, fault["field"].(string))
    }

    if "RuleTypeTaggedEmbed,items[].at,mapped[].at,pointer.at,promoted" != strings.Join(fields, ",") {
        t.Fatalf("expected a fault under every path, got %v", fields)
    }
}

func TestValidatorValidate_RuleTheTypeCannotPass_BlamesTheDeclaration(t *testing.T) {
    validatorInstance := NewValidator(ValidatorConfig{})
    now := time.Now()

    for name, value := range map[string]*time.Time{"set": &now, "null": nil} {
        answer := ruleTypeAnswer(t, validatorInstance, "notBlank", reflect.ValueOf(value))
        if nil == answer {
            t.Fatalf("%s: expected the value refused", name)
        }

        if "value" != answer.Field() || ErrorRuleTypeMismatch != answer.Code() || "the rule cannot pass for the field's type" != answer.Message() {
            t.Fatalf("%s: expected the declaration blamed, got %#v", name, answer)
        }

        if context := answer.Context(); "notBlank" != context["rule"] || "the rule reads a string and the field is *time.Time" != context["cause"] {
            t.Fatalf("%s: expected the rule and the cause in the context, got %#v", name, context)
        }

        collection := ValidationErrors{answer}
        if false == collection.HasRuleWiringError() || nil != collection.WithoutRuleWiringContext()[0].Context() {
            t.Fatalf("%s: expected a wiring error whose context the client does not see", name)
        }
    }
}

func TestValidatorValidate_NullUnderARuleOnlyNullPasses_StillPasses(t *testing.T) {
    if answer := ruleTypeAnswer(t, NewValidator(ValidatorConfig{}), "max=5", reflect.ValueOf((*int)(nil))); nil != answer {
        t.Fatalf("expected the null to pass as before, got %v", answer)
    }
}

func TestValidatorValidate_ValueTheRuleCanPass_KeepsTheConstraintsOwnAnswer(t *testing.T) {
    if answer := ruleTypeAnswer(t, NewValidator(ValidatorConfig{}), "greaterThan=5", reflect.ValueOf(1)); nil == answer || ConstraintGreaterThanErrorSmallerThan != answer.Code() {
        t.Fatalf("expected the constraint's own code, got %#v", answer)
    }

    if answer := ruleTypeAnswer(t, NewValidator(ValidatorConfig{}), "notBlank", reflect.ValueOf(new(any)).Elem()); nil == answer || ConstraintNotBlankErrorIsBlank != answer.Code() {
        t.Fatalf("expected an interface-typed field to keep the constraint's own code, got %#v", answer)
    }
}

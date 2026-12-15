package validation

import (
    "fmt"
    "math"
    "reflect"

    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    validationcontract "github.com/precision-soft/melody/v4/validation/contract"
)

const (
    ConstraintLessThan                 = "lessThan"
    ConstraintLessThanErrorGreaterThan = "greaterThanMax"
    ConstraintLessThanErrorNotNumeric  = "notNumeric"
)

func NewLessThan(max int) *LessThan {
    return &LessThan{
        max: max,
    }
}

type LessThan struct {
    max int
}

func (instance *LessThan) Validate(validationContext validationcontract.ValidationContext, value any) validationcontract.ValidationError {
    if nil == value {
        return nil
    }

    reflectedValue := reflect.ValueOf(value)
    for {
        if reflect.Invalid == reflectedValue.Kind() {
            return NewValidationError(validationContext.Field, "value is invalid", ConstraintLessThanErrorGreaterThan, nil)
        }

        if (reflect.Pointer == reflectedValue.Kind()) || (reflect.Interface == reflectedValue.Kind()) {
            if true == reflectedValue.IsNil() {
                return NewValidationError(
                    validationContext.Field,
                    fmt.Sprintf("value must be less than %d", instance.max),
                    ConstraintLessThanErrorGreaterThan,
                    map[string]any{
                        "max": instance.max,
                    },
                )
            }

            reflectedValue = reflectedValue.Elem()
            continue
        }

        break
    }

    switch reflectedValue.Kind() {
    case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
        actual := reflectedValue.Int()
        if actual >= int64(instance.max) {
            return NewValidationError(
                validationContext.Field,
                fmt.Sprintf("value must be less than %d", instance.max),
                ConstraintLessThanErrorGreaterThan,
                map[string]any{
                    "max":    instance.max,
                    "actual": actual,
                },
            )
        }

        return nil

    case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
        actual := reflectedValue.Uint()

        if 0 > instance.max {
            return NewValidationError(
                validationContext.Field,
                fmt.Sprintf("value must be less than %d", instance.max),
                ConstraintLessThanErrorGreaterThan,
                map[string]any{
                    "max":    instance.max,
                    "actual": actual,
                },
            )
        }

        if actual >= uint64(instance.max) {
            return NewValidationError(
                validationContext.Field,
                fmt.Sprintf("value must be less than %d", instance.max),
                ConstraintLessThanErrorGreaterThan,
                map[string]any{
                    "max":    instance.max,
                    "actual": actual,
                },
            )
        }

        return nil

    case reflect.Float32, reflect.Float64:
        actual := reflectedValue.Float()
        /* the comparison is exact at every magnitude, since float64(instance.max) would round a bound above 2^53 */
        if true == math.IsNaN(actual) || 0 <= compareFloat64ToIntBound(actual, instance.max) {
            return NewValidationError(
                validationContext.Field,
                fmt.Sprintf("value must be less than %d", instance.max),
                ConstraintLessThanErrorGreaterThan,
                map[string]any{
                    "max":    instance.max,
                    "actual": contextFloat(actual),
                },
            )
        }

        return nil

    default:
        return NewValidationError(validationContext.Field, "value must be numeric", ConstraintLessThanErrorNotNumeric, nil)
    }
}

func (instance *LessThan) Max() int {
    return instance.max
}

func (instance *LessThan) WithParameters(parameters map[string]string) (validationcontract.Constraint, error) {
    if refusal := refuseUnreadParameters(ConstraintLessThan, parameters, []string{"value"}); nil != refusal {
        return nil, refusal
    }

    valueString, exists := parameters["value"]
    if false == exists {
        return nil, exception.NewError(
            "less than constraint requires a value parameter",
            exceptioncontract.Context{
                "parameters": parameters,
            },
            nil,
        )
    }

    parsed, ok := parseIntStrict(valueString)
    if false == ok {
        return nil, exception.NewError(
            "invalid less than parameter",
            exceptioncontract.Context{
                "value": valueString,
            },
            nil,
        )
    }

    return NewLessThan(parsed), nil
}

var _ validationcontract.Constraint = (*LessThan)(nil)
var _ validationcontract.ParameterizedConstraint = (*LessThan)(nil)

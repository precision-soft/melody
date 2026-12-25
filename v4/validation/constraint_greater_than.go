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
    ConstraintGreaterThan                 = "greaterThan"
    ConstraintGreaterThanErrorSmallerThan = "smallerThan"
    ConstraintGreaterThanErrorNotNumeric  = "notNumeric"
)

func NewGreaterThan(min int) *GreaterThan {
    return &GreaterThan{
        min: min,
    }
}

type GreaterThan struct {
    min int
}

func (instance *GreaterThan) Validate(validationContext validationcontract.ValidationContext, value any) validationcontract.ValidationError {
    if nil == value {
        return nil
    }

    reflectedValue := reflect.ValueOf(value)
    for {
        if reflect.Invalid == reflectedValue.Kind() {
            return NewValidationError(validationContext.Field, "value is invalid", ConstraintGreaterThanErrorSmallerThan, nil)
        }

        if (reflect.Pointer == reflectedValue.Kind()) || (reflect.Interface == reflectedValue.Kind()) {
            if true == reflectedValue.IsNil() {
                return NewValidationError(
                    validationContext.Field,
                    fmt.Sprintf("value must be greater than %d", instance.min),
                    ConstraintGreaterThanErrorSmallerThan,
                    map[string]any{
                        "min": instance.min,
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
        if actual <= int64(instance.min) {
            return NewValidationError(
                validationContext.Field,
                fmt.Sprintf("value must be greater than %d", instance.min),
                ConstraintGreaterThanErrorSmallerThan,
                map[string]any{
                    "min":    instance.min,
                    "actual": actual,
                },
            )
        }

        return nil

    case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
        actual := reflectedValue.Uint()

        if 0 > instance.min {
            return nil
        }

        if actual <= uint64(instance.min) {
            return NewValidationError(
                validationContext.Field,
                fmt.Sprintf("value must be greater than %d", instance.min),
                ConstraintGreaterThanErrorSmallerThan,
                map[string]any{
                    "min":    instance.min,
                    "actual": actual,
                },
            )
        }

        return nil

    case reflect.Float32, reflect.Float64:
        actual := reflectedValue.Float()
        /* the comparison is exact at every magnitude, since float64(instance.min) would round a bound above 2^53 */
        if true == math.IsNaN(actual) || 0 >= compareFloat64ToIntBound(actual, instance.min) {
            return NewValidationError(
                validationContext.Field,
                fmt.Sprintf("value must be greater than %d", instance.min),
                ConstraintGreaterThanErrorSmallerThan,
                map[string]any{
                    "min":    instance.min,
                    "actual": contextFloat(actual),
                },
            )
        }

        return nil

    default:
        return NewValidationError(validationContext.Field, "value must be numeric", ConstraintGreaterThanErrorNotNumeric, nil)
    }
}

func (instance *GreaterThan) Min() int {
    return instance.min
}

func (instance *GreaterThan) WithParameters(parameters map[string]string) (validationcontract.Constraint, error) {
    if refusal := refuseUnreadParameters(ConstraintGreaterThan, parameters, []string{"value"}); nil != refusal {
        return nil, refusal
    }

    valueString, exists := parameters["value"]
    if false == exists {
        return nil, exception.NewError(
            "greater than constraint requires a value parameter",
            exceptioncontract.Context{
                "parameters": parameters,
            },
            nil,
        )
    }

    parsed, ok := parseIntStrict(valueString)
    if false == ok {
        return nil, exception.NewError(
            "invalid greater than parameter",
            exceptioncontract.Context{
                "value": valueString,
            },
            nil,
        )
    }

    return NewGreaterThan(parsed), nil
}

var _ validationcontract.Constraint = (*GreaterThan)(nil)
var _ validationcontract.ParameterizedConstraint = (*GreaterThan)(nil)

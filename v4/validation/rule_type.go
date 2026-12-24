package validation

import (
    "fmt"
    "math"
    "reflect"

    validationcontract "github.com/precision-soft/melody/v4/validation/contract"
)

const ruleTypeMismatchMessage = "the rule cannot pass for the field's type"

/* a named pointer type can dereference to itself, so the hops are counted */
const maxJudgedPointerDepth = 64

/* judgedValueType answers the type a constraint reads once it dereferenced the field, and false for a field only its value can judge: an interface, or a pointer type that reaches itself. */
func judgedValueType(fieldType reflect.Type) (reflect.Type, bool) {
    valueType := fieldType

    for hop := 0; reflect.Pointer == valueType.Kind(); hop++ {
        if maxJudgedPointerDepth <= hop {
            return nil, false
        }

        valueType = valueType.Elem()
    }

    return valueType, reflect.Interface != valueType.Kind()
}

/* ruleTypeFault answers why no value of the field's type but null passes the constraint, "" when one can or the constraint is not the framework's own. */
func ruleTypeFault(constraint validationcontract.Constraint, fieldType reflect.Type) string {
    valueType, judged := judgedValueType(fieldType)
    if false == judged {
        return ""
    }

    /* a pattern that does not compile is the fault to name, whatever the type */
    if regex, isRegex := constraint.(*Regex); true == isRegex && nil != regex.err {
        return ""
    }

    kind := valueType.Kind()

    switch typedConstraint := constraint.(type) {
    case *NotBlank:
        if reflect.String == kind {
            return ""
        }

        return fmt.Sprintf("the rule reads a string and the field is %s", fieldType)
    case *Email, *MinLength, *MaxLength, *Regex, *Numeric, *Alpha, *Alphanumeric:
        if reflect.String == kind {
            return ""
        }

        cause := fmt.Sprintf("the rule reads a string and the field is %s", fieldType)
        if reflect.Pointer == fieldType.Kind() {
            cause = cause + ": only null passes"
        }

        return cause
    case *NotEmpty:
        return notEmptyTypeFault(valueType, fieldType)
    case *GreaterThan:
        return comparisonTypeFault(valueType, fieldType, typedConstraint.min, true)
    case *LessThan:
        return comparisonTypeFault(valueType, fieldType, typedConstraint.max, false)
    default:
        return ""
    }
}

func notEmptyTypeFault(valueType reflect.Type, fieldType reflect.Type) string {
    switch valueType.Kind() {
    case reflect.String, reflect.Slice, reflect.Map:
        return ""
    case reflect.Array:
        if 0 < valueType.Len() {
            return ""
        }

        return fmt.Sprintf("the rule refuses an empty value and the field is %s, which holds no element", fieldType)
    default:
        return fmt.Sprintf("the rule reads a string, an array, a slice or a map and the field is %s", fieldType)
    }
}

func comparisonTypeFault(valueType reflect.Type, fieldType reflect.Type, limit int, greater bool) string {
    satisfiable := true

    switch valueType.Kind() {
    case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
        highest := int64(math.MaxInt64) >> (64 - valueType.Bits())
        if true == greater {
            satisfiable = int64(limit) < highest
        } else {
            satisfiable = int64(limit) > -highest-1
        }
    case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
        highest := uint64(math.MaxUint64) >> (64 - valueType.Bits())
        if true == greater {
            satisfiable = 0 > limit || uint64(limit) < highest
        } else {
            satisfiable = 0 < limit
        }
    case reflect.Float32, reflect.Float64:
        return ""
    default:
        return fmt.Sprintf("the rule reads a number and the field is %s", fieldType)
    }

    if true == satisfiable {
        return ""
    }

    comparison := "less"
    if true == greater {
        comparison = "greater"
    }

    spelled := valueType.Kind().String()
    if fieldType.String() != spelled {
        spelled = fmt.Sprintf("%s (%s)", spelled, fieldType)
    }

    return fmt.Sprintf("no %s is %s than %d", spelled, comparison, limit)
}

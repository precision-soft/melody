package bag

import (
    bagcontract "github.com/precision-soft/melody/v4/bag/contract"
    "github.com/precision-soft/melody/v4/internal"
)

func StringSliceStrict(parameterBag bagcontract.ParameterBag, name string) ([]string, bool, error) {
    value, exists := parameterBag.Get(name)
    if false == exists {
        return nil, false, nil
    }

    if nil == value {
        return nil, false, nil
    }

    switch typedValue := value.(type) {
    case []string:
        /* a typed-nil slice reads as absent */
        if nil == typedValue {
            return nil, false, nil
        }

        copied := make([]string, len(typedValue))
        copy(copied, typedValue)

        return copied, true, nil
    case string:
        return []string{typedValue}, true, nil
    default:
        return nil, true, internal.ParseError(name, "stringSlice", value, nil)
    }
}

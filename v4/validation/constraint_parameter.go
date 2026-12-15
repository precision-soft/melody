package validation

import (
    "slices"
    "sort"

    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
)

/* refuseUnreadParameters refuses a tag parameter the constraint does not read, so min(value=3,max=9) is not min(value=3) in silence */
func refuseUnreadParameters(constraintName string, parameters map[string]string, readNames []string) error {
    names := make([]string, 0, len(parameters))
    for name := range parameters {
        names = append(names, name)
    }
    sort.Strings(names)

    for _, name := range names {
        if false == slices.Contains(readNames, name) {
            return exception.NewError(
                "the constraint does not read the parameter",
                exceptioncontract.Context{
                    "constraint": constraintName,
                    "parameter":  name,
                    "parameters": parameters,
                    "reads":      readNames,
                },
                nil,
            )
        }
    }

    return nil
}

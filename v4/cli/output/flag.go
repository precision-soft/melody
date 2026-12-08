package output

import (
    clicontract "github.com/precision-soft/melody/v4/cli/contract"
    "github.com/precision-soft/melody/v4/exception"
)

const (
    FlagNameFormat        = "format"
    FlagNameNoColor       = "no-color"
    FlagNameVerbose       = "verbose"
    FlagNameVerbosity     = "verbosity"
    FlagNameQuiet         = "quiet"
    FlagNameOrder         = "order"
    FlagNameLimit         = "limit"
    FlagNameOffset        = "offset"
    FlagNameTableMaxWidth = "table-width"
)

func MergeFlags(
    standard []clicontract.Flag,
    commandSpecific []clicontract.Flag,
) []clicontract.Flag {
    if 0 == len(commandSpecific) {
        return standard
    }

    merged := make([]clicontract.Flag, 0, len(standard)+len(commandSpecific))
    merged = append(merged, standard...)
    merged = append(merged, commandSpecific...)

    /* a duplicated name is refused at the line that declares it: the parser resolves a name to the first declaration, so a command flag reusing a standard name would be silently inert */
    seenFlagNames := map[string]bool{}
    for _, flag := range merged {
        /* read through the interface: a typed nil flag would pass a plain comparison, and the next line dereferences it */
        if true == exception.IsNil(flag) {
            exception.Panic(
                exception.NewError("cli flag may not be nil in merge", nil, nil),
            )
        }

        /* every alias is a name the parser resolves, so an alias meeting another flag's name or alias is a duplicate too */
        flagNames := flag.Names()
        if 0 == len(flagNames) {
            flagNames = []string{""}
        }

        for _, flagName := range flagNames {
            if true == seenFlagNames[flagName] {
                exception.Panic(
                    exception.NewError(
                        "cli flag name declared twice",
                        map[string]any{
                            "flagName": flagName,
                        },
                        nil,
                    ),
                )
            }

            seenFlagNames[flagName] = true
        }
    }

    return merged
}

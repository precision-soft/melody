package cli

import (
    "fmt"
    "strings"

    clicontract "github.com/precision-soft/melody/v4/cli/contract"
    "github.com/precision-soft/melody/v4/cli/output"
)

/* NormalizeVerbosityArguments rewrites the repeated short verbosity flag, -v, -vv, -vvv, into the level the cli library reads, --verbosity=N, since the library has no notion of a repeated letter. flags are the dispatched command's: a token standing as the value of the flag before it, one of them that takes a value and is written without "=", is that flag's value and is never rewritten, as the library reads it. Every other argument passes through untouched, and so does everything after the "--" terminator, which belongs to the command. DispatchCommand and Root.NormalizeVerbosityArguments both call it; a second pass changes nothing. */
func NormalizeVerbosityArguments(arguments []string, flags []clicontract.Flag) []string {
    if 0 == len(arguments) {
        return arguments
    }

    valueFlagNames := valueTakingFlagNames(flags)

    normalized := make([]string, 0, len(arguments))
    stopNormalization := false
    valueExpected := false

    for _, argument := range arguments {
        if true == stopNormalization {
            normalized = append(normalized, argument)
            continue
        }

        if true == valueExpected {
            valueExpected = false
            normalized = append(normalized, argument)
            continue
        }

        if "--" == argument {
            stopNormalization = true
            normalized = append(normalized, argument)
            continue
        }

        if true == isVerbosityShortFlag(argument) {
            normalized = append(
                normalized,
                fmt.Sprintf(
                    "--%s=%d",
                    output.FlagNameVerbosity,
                    len(argument)-1,
                ),
            )

            continue
        }

        valueExpected = expectsSeparateValue(argument, valueFlagNames)
        normalized = append(normalized, argument)
    }

    return normalized
}

func isVerbosityShortFlag(argument string) bool {
    if 2 > len(argument) || false == strings.HasPrefix(argument, "-v") {
        return false
    }

    for _, runeValue := range argument[2:] {
        if 'v' != runeValue {
            return false
        }
    }

    return true
}

/* valueTakingFlagNames answers every spelling of the flags that take a value; a flag that cannot say whether it takes one reads as taking none */
func valueTakingFlagNames(flags []clicontract.Flag) map[string]struct{} {
    names := make(map[string]struct{})

    for _, flag := range flags {
        valueTaker, isValueTaker := flag.(interface{ TakesValue() bool })
        if false == isValueTaker || false == valueTaker.TakesValue() {
            continue
        }

        for _, name := range flag.Names() {
            names[name] = struct{}{}
        }
    }

    return names
}

/* expectsSeparateValue answers whether the library reads the next token as the value of this one: a flag of one or two dashes naming a value-taking flag, with no "=" */
func expectsSeparateValue(argument string, valueFlagNames map[string]struct{}) bool {
    if 2 > len(argument) || false == strings.HasPrefix(argument, "-") {
        return false
    }

    /* a value attached with "=" leaves a name no flag carries */
    _, takesValue := valueFlagNames[strings.TrimPrefix(strings.TrimPrefix(argument, "-"), "-")]

    return takesValue
}

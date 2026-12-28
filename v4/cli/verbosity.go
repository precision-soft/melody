package cli

import (
    "fmt"
    "strings"

    clicontract "github.com/precision-soft/melody/v4/cli/contract"
    "github.com/precision-soft/melody/v4/cli/output"
)

/* NormalizeVerbosityArguments rewrites -v, -vv and -vvv into --verbosity=N, leaving a flag's value, a flag of the command spelled v and everything after "--" untouched; a second pass changes nothing. */
func NormalizeVerbosityArguments(arguments []string, flags []clicontract.Flag) []string {
    if 0 == len(arguments) {
        return arguments
    }

    valueFlagNames := valueTakingFlagNames(flags)
    declaredFlagNames := allFlagNames(flags)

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

        /* a command's own flag spelled v, vv or vvv is that flag, not the verbosity */
        _, declaredFlag := declaredFlagNames[argument[min(1, len(argument)):]]
        if true == isVerbosityShortFlag(argument) && false == declaredFlag {
            normalized = append(
                normalized,
                fmt.Sprintf(
                    "--%s=%d",
                    output.VerbosityFlagName,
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

func allFlagNames(flags []clicontract.Flag) map[string]struct{} {
    names := make(map[string]struct{})

    for _, flag := range flags {
        for _, name := range flag.Names() {
            names[name] = struct{}{}
        }
    }

    return names
}

func valueTakingFlagNames(flags []clicontract.Flag) map[string]struct{} {
    names := make(map[string]struct{})

    for _, flag := range flags {
        if false == takesValue(flag) {
            continue
        }

        for _, name := range flag.Names() {
            names[name] = struct{}{}
        }
    }

    return names
}

/* takesValue asks TakesValue first, since the library's own flags answer IsBoolFlag only once parsed; without it the engine reads a value for every flag but one that says it is a bool flag */
func takesValue(flag clicontract.Flag) bool {
    if valueTaker, isValueTaker := flag.(interface{ TakesValue() bool }); true == isValueTaker {
        return valueTaker.TakesValue()
    }

    boolFlag, isBoolFlag := flag.(interface{ IsBoolFlag() bool })

    return false == isBoolFlag || false == boolFlag.IsBoolFlag()
}

/* expectsSeparateValue answers whether the library reads the next token as the value of this one: a flag of one or two dashes naming a value-taking flag, with no "=" */
func expectsSeparateValue(argument string, valueFlagNames map[string]struct{}) bool {
    if 2 > len(argument) || false == strings.HasPrefix(argument, "-") {
        return false
    }

    /* a value attached with "=" leaves a name no flag carries */
    _, isValueFlag := valueFlagNames[strings.TrimPrefix(strings.TrimPrefix(argument, "-"), "-")]

    return isValueFlag
}

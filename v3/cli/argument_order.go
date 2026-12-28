package cli

import (
    "strings"
    "unicode"
    "unicode/utf8"

    clicontract "github.com/precision-soft/melody/v3/cli/contract"
    "github.com/precision-soft/melody/v3/exception"
    exceptioncontract "github.com/precision-soft/melody/v3/exception/contract"
)

/* refuseArgumentThatHidesTheRest refuses a line the engine would read in part, with no error: it stops at a blank argument or a lone "-", losing what follows, and reads every flag after an argument such as -5 as text. The error names the position alone, since an argument may be a secret. */
func refuseArgumentThatHidesTheRest(arguments []string, flags []clicontract.Flag) error {
    valueFlagNames := valueTakingFlagNames(flags)

    for index := 1; index < len(arguments)-1; index = index + 1 {
        argument := strings.TrimSpace(arguments[index])
        if "--" == argument {
            return nil
        }

        if "" == argument || "-" == argument {
            /* blank arguments after it, a script's unset variables, lose nothing */
            for _, following := range arguments[index+1:] {
                if "" != strings.TrimSpace(following) {
                    return newHiddenArgumentsError(index)
                }
            }

            return nil
        }

        if true == expectsSeparateValue(argument, valueFlagNames) {
            index = index + 1

            continue
        }

        if true == strings.HasPrefix(argument, "-") && false == isFlagShaped(argument) {
            for _, following := range arguments[index+1:] {
                if "--" == following {
                    return nil
                }

                if true == isFlagShaped(following) {
                    return newHiddenArgumentsError(index)
                }
            }

            return nil
        }
    }

    return nil
}

func isFlagShaped(argument string) bool {
    if 3 <= len(argument) && true == strings.HasPrefix(argument, "--") {
        return true
    }

    if 2 > len(argument) || '-' != argument[0] {
        return false
    }

    first, _ := utf8.DecodeRuneInString(argument[1:])

    return unicode.IsLetter(first)
}

func newHiddenArgumentsError(position int) error {
    return exception.NewError(
        "a command line argument that is empty, a lone dash or a dash before something other than a letter hides the arguments after it - put the flags first, then --, then such an argument",
        exceptioncontract.Context{"position": position},
        nil,
    )
}

/* valueTakingFlagNames answers every spelling of the flags that take a value */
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

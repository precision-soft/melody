package cli

import (
    "strings"
    "unicode"
    "unicode/utf8"

    clicontract "github.com/precision-soft/melody/v4/cli/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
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
                following = strings.TrimSpace(following)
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

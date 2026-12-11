package output

import (
    "fmt"

    clicontract "github.com/precision-soft/melody/v4/cli/contract"
    "github.com/precision-soft/melody/v4/exception"
    urfavecli "github.com/urfave/cli/v3"
)

func positiveIntValidator(flagName string) func(value int) error {
    return func(value int) error {
        if 1 > value {
            return exception.NewError(
                fmt.Sprintf("%s must be at least 1", flagName),
                map[string]any{
                    "flagName": flagName,
                    "value":    value,
                },
                nil,
            )
        }

        return nil
    }
}

func nonNegativeIntValidator(flagName string) func(value int) error {
    return func(value int) error {
        if 0 > value {
            return exception.NewError(
                fmt.Sprintf("%s may not be negative", flagName),
                map[string]any{
                    "flagName": flagName,
                    "value":    value,
                },
                nil,
            )
        }

        return nil
    }
}

/* DecimalIntegerConfig pins an integer flag to base ten. */
var DecimalIntegerConfig = urfavecli.IntegerConfig{Base: 10}

/* StandardFlags returns the flag set every melody command accepts, quiet by default; see .documentation/package/CLI.md. */
func StandardFlags() []clicontract.Flag {
    return []clicontract.Flag{
        &clicontract.StringFlag{
            Name:  FlagNameFormat,
            Usage: "output format: table|json|json-pretty (json is one document per line)",
            Value: string(FormatTable),
            Validator: func(value string) error {
                _, parseErr := parseFormat(value)

                return parseErr
            },
        },
        &clicontract.BoolFlag{
            Name:  FlagNameNoColor,
            Usage: "disable ansi colors",
            Value: false,
        },
        &clicontract.BoolFlag{
            Name:  FlagNameVerbose,
            Usage: "include advanced details",
            Value: false,
        },
        &clicontract.IntFlag{
            Name:      FlagNameVerbosity,
            Usage:     "verbosity level (0..n). supports -v/-vv/-vvv via argument normalization",
            Value:     0,
            Validator: nonNegativeIntValidator(FlagNameVerbosity),
            Config:    DecimalIntegerConfig,
        },
        &clicontract.BoolFlag{
            Name:  FlagNameQuiet,
            Usage: "suppress headers and non-essential output",
            Value: true,
        },
        &clicontract.StringFlag{
            Name:  FlagNameOrder,
            Usage: "sort order: asc|desc",
            Value: string(SortOrderAscending),
            Validator: func(value string) error {
                _, parseErr := parseSortOrder(value)

                return parseErr
            },
        },
        &clicontract.IntFlag{
            Name:      FlagNameLimit,
            Usage:     "max number of items (left out = no limit)",
            Value:     0,
            Validator: nonNegativeIntValidator(FlagNameLimit),
            Config:    DecimalIntegerConfig,
        },
        &clicontract.IntFlag{
            Name:      FlagNameOffset,
            Usage:     "offset for item list pagination",
            Value:     0,
            Validator: nonNegativeIntValidator(FlagNameOffset),
            Config:    DecimalIntegerConfig,
        },
        &clicontract.IntFlag{
            Name:      FlagNameTableMaxWidth,
            Usage:     fmt.Sprintf("max table width in characters, at least 1 (left out = %d)", defaultTableMaxWidth),
            Value:     defaultTableMaxWidth,
            Validator: positiveIntValidator(FlagNameTableMaxWidth),
            Config:    DecimalIntegerConfig,
        },
    }
}

/* DebugFlags returns StandardFlags with quiet defaulting to false: an introspection command exists to be read by a person, so the headers and context quiet suppresses are part of its answer. */
func DebugFlags() []clicontract.Flag {
    flags := StandardFlags()

    for _, flag := range flags {
        boolFlag, ok := flag.(*clicontract.BoolFlag)
        if false == ok {
            continue
        }

        if FlagNameQuiet == boolFlag.Name {
            boolFlag.Value = false
        }
    }

    return flags
}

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

/* DecimalIntegerConfig answers the config that pins an integer flag to base ten, a value so no caller can change it for every other flag. */
func DecimalIntegerConfig() urfavecli.IntegerConfig {
    return urfavecli.IntegerConfig{Base: 10}
}

/* StandardFlags returns the flag set every melody command accepts, quiet by default; see .documentation/package/CLI.md. */
func StandardFlags() []clicontract.Flag {
    return []clicontract.Flag{
        &clicontract.StringFlag{
            Name:  FormatFlagName,
            Usage: "output format: table|json|json-pretty (json is one document per line)",
            Value: string(FormatTable),
            Validator: func(value string) error {
                _, parseErr := parseFormat(value)

                return parseErr
            },
        },
        &clicontract.BoolFlag{
            Name:  NoColorFlagName,
            Usage: "disable ansi colors",
            Value: false,
        },
        &clicontract.BoolFlag{
            Name:  VerboseFlagName,
            Usage: "include advanced details",
            Value: false,
        },
        &clicontract.IntFlag{
            Name:      VerbosityFlagName,
            Usage:     "verbosity level (0..n). supports -v/-vv/-vvv via argument normalization",
            Value:     0,
            Validator: nonNegativeIntValidator(VerbosityFlagName),
            Config:    DecimalIntegerConfig(),
        },
        &clicontract.BoolFlag{
            Name:  QuietFlagName,
            Usage: "suppress headers and non-essential output",
            Value: true,
        },
        &clicontract.StringFlag{
            Name:  OrderFlagName,
            Usage: "sort order: asc|desc",
            Value: string(SortOrderAscending),
            Validator: func(value string) error {
                _, parseErr := parseSortOrder(value)

                return parseErr
            },
        },
        &clicontract.IntFlag{
            Name:      LimitFlagName,
            Usage:     "max number of items (left out = no limit)",
            Value:     0,
            Validator: nonNegativeIntValidator(LimitFlagName),
            Config:    DecimalIntegerConfig(),
        },
        &clicontract.IntFlag{
            Name:      OffsetFlagName,
            Usage:     "offset for item list pagination",
            Value:     0,
            Validator: nonNegativeIntValidator(OffsetFlagName),
            Config:    DecimalIntegerConfig(),
        },
        &clicontract.IntFlag{
            Name:      TableMaxWidthFlagName,
            Usage:     fmt.Sprintf("max table width in characters, at least 1 (left out = %d)", defaultTableMaxWidth),
            Value:     defaultTableMaxWidth,
            Validator: positiveIntValidator(TableMaxWidthFlagName),
            Config:    DecimalIntegerConfig(),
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

        if QuietFlagName == boolFlag.Name {
            boolFlag.Value = false
        }
    }

    return flags
}

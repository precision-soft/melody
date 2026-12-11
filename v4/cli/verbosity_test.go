package cli

import (
    "testing"

    clicontract "github.com/precision-soft/melody/v4/cli/contract"
    "github.com/precision-soft/melody/v4/cli/output"
)

func TestNormalizeVerbosityArguments_RewritesOnlyTheRepeatedVerbosityFlag(t *testing.T) {
    cases := []struct {
        name      string
        arguments []string
        expected  []string
    }{
        {
            name:      "no arguments at all",
            arguments: []string{},
            expected:  []string{},
        },
        {
            name:      "a single -v becomes level one",
            arguments: []string{"app", "work", "-v"},
            expected:  []string{"app", "work", "--" + output.FlagNameVerbosity + "=1"},
        },
        {
            name:      "the repeated letter becomes the level",
            arguments: []string{"app", "work", "-vvv"},
            expected:  []string{"app", "work", "--" + output.FlagNameVerbosity + "=3"},
        },
        {
            name:      "a long flag is left to the library",
            arguments: []string{"app", "work", "--verbose"},
            expected:  []string{"app", "work", "--verbose"},
        },
        {
            name:      "a short flag that is not the verbosity one passes through",
            arguments: []string{"app", "work", "-x"},
            expected:  []string{"app", "work", "-x"},
        },
        {
            name:      "a short flag that merely starts with v passes through",
            arguments: []string{"app", "work", "-vx"},
            expected:  []string{"app", "work", "-vx"},
        },
        {
            name:      "a lone dash is not a flag",
            arguments: []string{"app", "work", "-"},
            expected:  []string{"app", "work", "-"},
        },
        {
            name:      "everything after the terminator belongs to the command",
            arguments: []string{"app", "work", "-vv", "--", "-vv", "-v"},
            expected:  []string{"app", "work", "--" + output.FlagNameVerbosity + "=2", "--", "-vv", "-v"},
        },
    }

    for _, testCase := range cases {
        t.Run(testCase.name, func(t *testing.T) {
            normalized := NormalizeVerbosityArguments(testCase.arguments, nil)

            if len(testCase.expected) != len(normalized) {
                t.Fatalf("expected %d arguments, got %d: %#v", len(testCase.expected), len(normalized), normalized)
            }

            for index := range testCase.expected {
                if testCase.expected[index] != normalized[index] {
                    t.Fatalf("expected argument %d to be %q, got %q", index, testCase.expected[index], normalized[index])
                }
            }
        })
    }
}

func TestNormalizeVerbosityArguments_LeavesTheValueOfAValueTakingFlagAlone(t *testing.T) {
    flags := []clicontract.Flag{
        &clicontract.StringFlag{Name: "pattern", Aliases: []string{"p"}},
        &clicontract.BoolFlag{Name: "dry-run"},
    }

    verbosityTwo := "--" + output.FlagNameVerbosity + "=2"
    verbosityOne := "--" + output.FlagNameVerbosity + "=1"

    cases := []struct {
        name      string
        arguments []string
        expected  []string
    }{
        {
            name:      "the value of a value-taking flag is kept",
            arguments: []string{"work", "--pattern", "-vv"},
            expected:  []string{"work", "--pattern", "-vv"},
        },
        {
            name:      "the value of an alias spelled with one dash is kept",
            arguments: []string{"work", "-p", "-vv", "-v"},
            expected:  []string{"work", "-p", "-vv", verbosityOne},
        },
        {
            name:      "a standalone -vv is still rewritten",
            arguments: []string{"work", "-vv"},
            expected:  []string{"work", verbosityTwo},
        },
        {
            name:      "a bool flag before -v does not swallow it",
            arguments: []string{"work", "--dry-run", "-v"},
            expected:  []string{"work", "--dry-run", verbosityOne},
        },
        {
            name:      "a value given with = leaves the next token to the rewrite",
            arguments: []string{"work", "--pattern=x", "-v"},
            expected:  []string{"work", "--pattern=x", verbosityOne},
        },
        {
            name:      "a terminator standing as a value is the value, not the terminator",
            arguments: []string{"work", "--pattern", "--", "-vv"},
            expected:  []string{"work", "--pattern", "--", verbosityTwo},
        },
        {
            name:      "the rewrite stops at the terminator",
            arguments: []string{"work", "--", "--pattern", "-vv"},
            expected:  []string{"work", "--", "--pattern", "-vv"},
        },
    }

    for _, testCase := range cases {
        t.Run(testCase.name, func(t *testing.T) {
            normalized := NormalizeVerbosityArguments(testCase.arguments, flags)

            if len(testCase.expected) != len(normalized) {
                t.Fatalf("expected %#v, got %#v", testCase.expected, normalized)
            }

            for index := range testCase.expected {
                if testCase.expected[index] != normalized[index] {
                    t.Fatalf("expected %#v, got %#v", testCase.expected, normalized)
                }
            }
        })
    }
}

func TestNormalizeVerbosityArguments_ACommandsOwnFlagSpelledVIsNeverRewritten(t *testing.T) {
    flags := []clicontract.Flag{
        &clicontract.BoolFlag{Name: "version", Aliases: []string{"v"}},
    }

    normalized := NormalizeVerbosityArguments([]string{"work", "-v", "-vv"}, flags)
    expected := []string{"work", "-v", "--" + output.FlagNameVerbosity + "=2"}
    if len(expected) != len(normalized) || expected[0] != normalized[0] || expected[1] != normalized[1] || expected[2] != normalized[2] {
        t.Fatalf("expected %#v, got %#v", expected, normalized)
    }
}

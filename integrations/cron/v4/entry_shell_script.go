package cron

import (
    "path/filepath"
    "slices"
    "strings"

    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
)

var shellScriptInterpreters = map[string]bool{
    "sh":   true,
    "bash": true,
    "dash": true,
    "zsh":  true,
    "ash":  true,
    "ksh":  true,
}

/* refuseShellScriptArguments refuses an entry whose Command runs a shell script through -c and that carries Arguments: appended after the script, the shell reads them as $0, $1 and the rest, never as words of the script, so the job would run without them. */
func refuseShellScriptArguments(commandName string, config *EntryConfig) error {
    if 0 == len(config.Arguments) || false == commandRunsShellScript(config.Command) {
        return nil
    }

    return exception.NewError(
        "cron: EntryConfig.Arguments follow an EntryConfig.Command that runs a shell script through -c, where the shell reads them as its positional parameters and never as words of the script; put the arguments inside the -c script and leave EntryConfig.Arguments empty",
        exceptioncontract.Context{
            "commandName": commandName,
            "program":     config.Command[0],
            "words":       len(config.Command),
            "fields":      "EntryConfig.Command, EntryConfig.Arguments",
        },
        ErrShellScriptArguments,
    )
}

/* commandWrapper is how a command that runs the rest of its words as another command reads its own options: the short and long options taking a value, the operands it reads before the command, and the options that make it run a shell script itself */
type commandWrapper struct {
    shortOptionsWithValue string
    longOptionsWithValue  []string
    operands              int
    assignments           bool
    shortScriptOptions    string
    longScriptOptions     []string
}

/* the wrappers judged before the shell, each with its own option parsing; a wrapper not listed hides the shell behind it */
var shellCommandWrappers = map[string]commandWrapper{
    "env":     {shortOptionsWithValue: "uCS", longOptionsWithValue: []string{"--unset", "--chdir", "--split-string", "--default-signal", "--ignore-signal", "--block-signal"}, assignments: true},
    "nice":    {shortOptionsWithValue: "n", longOptionsWithValue: []string{"--adjustment"}},
    "flock":   {shortOptionsWithValue: "wEcC", longOptionsWithValue: []string{"--timeout", "--wait", "--conflict-exit-code", "--command"}, operands: 1, shortScriptOptions: "c", longScriptOptions: []string{"--command"}},
    "timeout": {shortOptionsWithValue: "ks", longOptionsWithValue: []string{"--kill-after", "--signal"}, operands: 1},
    "nohup":   {},
    "ionice":  {shortOptionsWithValue: "cnp", longOptionsWithValue: []string{"--class", "--classdata", "--pid", "--pgid", "--uid"}},
    "stdbuf":  {shortOptionsWithValue: "ioe", longOptionsWithValue: []string{"--input", "--output", "--error"}},
    "chrt":    {shortOptionsWithValue: "TPD", longOptionsWithValue: []string{"--sched-runtime", "--sched-period", "--sched-deadline"}, operands: 1},
    "setsid":  {},
}

/* the shell's options that take the next word as their value */
const shellShortOptionsWithValue = "oO"

var shellLongOptionsWithValue = []string{"--rcfile", "--init-file"}

/* commandRunsShellScript follows the known wrappers to the command they run, then reads the shell's options before its first operand: -c among them, alone or in a cluster such as -ec, runs a script; a word after the script file is the script's argument, never a flag */
func commandRunsShellScript(command []string) bool {
    for 0 < len(command) {
        name := filepath.Base(command[0])
        if true == shellScriptInterpreters[name] {
            return shellOptionsHoldScriptFlag(command[1:])
        }

        wrapper, known := shellCommandWrappers[name]
        if false == known {
            return false
        }

        wrapped, runsScript := wrapper.wrappedCommand(command[1:])
        if true == runsScript {
            return true
        }

        command = wrapped
    }

    return false
}

/* wrappedCommand answers the words of the command the wrapper runs, or that the wrapper runs a shell script itself, as flock -c does */
func (instance commandWrapper) wrappedCommand(words []string) ([]string, bool) {
    operandsLeft := instance.operands

    for index := 0; index < len(words); index = index + 1 {
        word := words[index]

        /* past --, env still reads its assignments before the command, and an operand is still an operand */
        if "--" == word {
            index = index + 1
            for true == instance.assignments && index < len(words) && true == strings.Contains(words[index], "=") {
                index = index + 1
            }

            index = index + operandsLeft
            if index > len(words) {
                return nil, false
            }

            return words[index:], false
        }

        if true == strings.HasPrefix(word, "--") {
            name, _, hasValue := strings.Cut(word, "=")
            if true == slices.Contains(instance.longScriptOptions, name) {
                return nil, true
            }

            if false == hasValue && true == slices.Contains(instance.longOptionsWithValue, name) {
                index = index + 1
            }

            continue
        }

        if 1 < len(word) && '-' == word[0] {
            for position, option := range word[1:] {
                if true == strings.ContainsRune(instance.shortScriptOptions, option) {
                    return nil, true
                }

                if true == strings.ContainsRune(instance.shortOptionsWithValue, option) {
                    /* the value is the rest of the cluster, or the next word */
                    if position == len(word)-2 {
                        index = index + 1
                    }

                    break
                }
            }

            continue
        }

        if true == instance.assignments && true == strings.Contains(word, "=") {
            continue
        }

        if 0 < operandsLeft {
            operandsLeft = operandsLeft - 1

            continue
        }

        return words[index:], false
    }

    return nil, false
}

func shellOptionsHoldScriptFlag(words []string) bool {
    for index := 0; index < len(words); index = index + 1 {
        word := words[index]

        if "--" == word || "-" == word {
            return false
        }

        if true == strings.HasPrefix(word, "--") {
            if true == slices.Contains(shellLongOptionsWithValue, word) {
                index = index + 1
            }

            continue
        }

        if 2 > len(word) || ('-' != word[0] && '+' != word[0]) {
            return false
        }

        if '-' == word[0] && true == isScriptFlagCluster(word) {
            return true
        }

        if true == strings.ContainsAny(word[1:], shellShortOptionsWithValue) {
            index = index + 1
        }
    }

    return false
}

/* isScriptFlagCluster answers whether element is -c alone or a cluster of short flags holding c, such as -ec */
func isScriptFlagCluster(element string) bool {
    if 2 > len(element) || '-' != element[0] {
        return false
    }

    for _, flag := range element[1:] {
        if false == (('a' <= flag && 'z' >= flag) || ('A' <= flag && 'Z' >= flag)) {
            return false
        }
    }

    return true == strings.ContainsRune(element[1:], 'c')
}

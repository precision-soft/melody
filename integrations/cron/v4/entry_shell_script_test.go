package cron

import (
    "errors"
    "fmt"
    "strings"
    "testing"

    "github.com/precision-soft/melody/v4/exception"
)

func TestRefuseShellScriptArguments_ReadsTheShellAndItsScriptFlag(t *testing.T) {
    for _, testCase := range []struct {
        name      string
        command   []string
        arguments []string
        refused   bool
    }{
        {name: "sh -c with arguments", command: []string{"sh", "-c", "app report"}, arguments: []string{"--format=json"}, refused: true},
        {name: "/bin/bash -ec with arguments", command: []string{"/bin/bash", "-ec", "app report"}, arguments: []string{"--format=json"}, refused: true},
        {name: "zsh -c after another flag", command: []string{"/usr/bin/zsh", "-e", "-c", "app report"}, arguments: []string{"--format=json"}, refused: true},
        {name: "dash -xc", command: []string{"dash", "-xc", "app"}, arguments: []string{"a"}, refused: true},
        {name: "ash and ksh", command: []string{"/sbin/ash", "-c", "app"}, arguments: []string{"a"}, refused: true},
        {name: "ksh", command: []string{"ksh", "-c", "app"}, arguments: []string{"a"}, refused: true},
        {name: "sh -c without arguments", command: []string{"sh", "-c", "app report --format=json"}, arguments: nil, refused: false},
        {name: "sh -c with an empty argument list", command: []string{"sh", "-c", "app report"}, arguments: []string{}, refused: false},
        {name: "nice running the application", command: []string{"nice", "-n", "10", "/usr/local/bin/app", "report"}, arguments: []string{"--format=json"}, refused: false},
        {name: "a shell running a script file", command: []string{"bash", "/opt/report.sh"}, arguments: []string{"--format=json"}, refused: false},
        {name: "a long flag holding c", command: []string{"bash", "--rcfile", "/etc/rc", "/opt/report.sh"}, arguments: []string{"a"}, refused: false},
        {name: "a non-shell whose flag is -c", command: []string{"/usr/bin/php", "-c", "/etc/php.ini", "bin/console"}, arguments: []string{"a"}, refused: false},
        {name: "no command", command: nil, arguments: []string{"a"}, refused: false},
        {name: "a script file followed by its own -force", command: []string{"bash", "/opt/job.sh", "-force"}, arguments: []string{"a"}, refused: false},
        {name: "a script file followed by -c prod", command: []string{"sh", "/opt/job.sh", "-c", "prod"}, arguments: []string{"a"}, refused: false},
        {name: "a script file after --", command: []string{"bash", "--", "/opt/job.sh", "-c"}, arguments: []string{"a"}, refused: false},
        {name: "bash -o pipefail -c", command: []string{"bash", "-o", "pipefail", "-c", "app"}, arguments: []string{"a"}, refused: true},
        {name: "bash -o naming a word with c before the script file", command: []string{"bash", "-o", "-c", "/opt/job.sh"}, arguments: []string{"a"}, refused: false},
        {name: "flock -n file sh -c", command: []string{"flock", "-n", "/var/lock/job", "sh", "-c", "app"}, arguments: []string{"a"}, refused: true},
        {name: "flock -w 5 file bash -c", command: []string{"flock", "-w", "5", "/var/lock/job", "bash", "-c", "app"}, arguments: []string{"a"}, refused: true},
        {name: "flock file -c", command: []string{"flock", "/var/lock/job", "-c", "app"}, arguments: []string{"a"}, refused: true},
        {name: "env bash -c", command: []string{"env", "bash", "-c", "app"}, arguments: []string{"a"}, refused: true},
        {name: "env with an assignment and -u", command: []string{"/usr/bin/env", "-u", "HOME", "LANG=C", "sh", "-c", "app"}, arguments: []string{"a"}, refused: true},
        {name: "nice sh -c", command: []string{"nice", "sh", "-c", "app"}, arguments: []string{"a"}, refused: true},
        {name: "timeout -k 5 60 sh -c", command: []string{"timeout", "-k", "5", "60", "sh", "-c", "app"}, arguments: []string{"a"}, refused: true},
        {name: "nohup ionice -c 3 nice -n 5 sh -c", command: []string{"nohup", "ionice", "-c", "3", "nice", "-n", "5", "sh", "-c", "app"}, arguments: []string{"a"}, refused: true},
        {name: "stdbuf -oL chrt -b 0 setsid bash -c", command: []string{"stdbuf", "-oL", "chrt", "-b", "0", "setsid", "bash", "-c", "app"}, arguments: []string{"a"}, refused: true},
        {name: "flock running the application", command: []string{"flock", "-n", "/var/lock/job", "/usr/local/bin/app"}, arguments: []string{"a"}, refused: false},
        {name: "env -- with an assignment sh -c", command: []string{"env", "--", "A=b", "sh", "-c", "app"}, arguments: []string{"a"}, refused: true},
        {name: "env -- running the application", command: []string{"env", "--", "A=b", "/usr/local/bin/app"}, arguments: []string{"a"}, refused: false},
        {name: "flock -- file sh -c", command: []string{"flock", "--", "/var/lock/job", "sh", "-c", "app"}, arguments: []string{"a"}, refused: true},
        {name: "flock -- ending the words", command: []string{"flock", "--"}, arguments: []string{"a"}, refused: false},
        {name: "flock --command", command: []string{"flock", "/var/lock/job", "--command", "app"}, arguments: []string{"a"}, refused: true},
        {name: "flock --command=", command: []string{"flock", "--command=app", "/var/lock/job"}, arguments: []string{"a"}, refused: true},
        {name: "timeout --signal TERM 60 sh -c", command: []string{"timeout", "--signal", "TERM", "60", "sh", "-c", "app"}, arguments: []string{"a"}, refused: true},
        {name: "env --chdir=/tmp sh -c", command: []string{"env", "--chdir=/tmp", "sh", "-c", "app"}, arguments: []string{"a"}, refused: true},
        {name: "nice --adjustment 5 sh -c", command: []string{"nice", "--adjustment", "5", "sh", "-c", "app"}, arguments: []string{"a"}, refused: true},
    } {
        refuseErr := refuseShellScriptArguments("reports:daily", &EntryConfig{Command: testCase.command, Arguments: testCase.arguments})
        if testCase.refused != (nil != refuseErr) {
            t.Fatalf("%s: expected refused %v, got %v", testCase.name, testCase.refused, refuseErr)
        }

        if nil == refuseErr {
            continue
        }

        if false == errors.Is(refuseErr, ErrShellScriptArguments) {
            t.Fatalf("%s: expected ErrShellScriptArguments, got %v", testCase.name, refuseErr)
        }

        context := exception.LogContext(refuseErr, exception.LogContextOptions{})
        if "reports:daily" != context["commandName"] || "EntryConfig.Command, EntryConfig.Arguments" != context["fields"] {
            t.Fatalf("%s: expected the command name and both fields named, got %v", testCase.name, context)
        }
    }
}

func TestRefuseShellScriptArguments_TheRefusalNamesTheProgramNeverTheScript(t *testing.T) {
    refuseErr := refuseShellScriptArguments("reports:daily", &EntryConfig{Command: []string{"sh", "-c", "tool --password=hunter2"}, Arguments: []string{"a"}})
    if nil == refuseErr {
        t.Fatal("expected the refusal")
    }

    context := exception.LogContext(refuseErr, exception.LogContextOptions{})
    if "sh" != context["program"] || 3 != context["words"] {
        t.Fatalf("expected the program and the word count named, got %v", context)
    }

    for key, value := range context {
        if true == strings.Contains(fmt.Sprint(value), "hunter2") {
            t.Fatalf("expected no context value to carry the script, %s does: %v", key, value)
        }
    }
}

//go:build unix

package cron

import (
    "path/filepath"
    "syscall"
    "testing"
    "time"

    clicontract "github.com/precision-soft/melody/v4/cli/contract"
)

func TestGenerateCommand_TheSweepDoesNotOpenANamedPipe(t *testing.T) {
    directory := t.TempDir()

    if fifoErr := syscall.Mkfifo(filepath.Join(directory, "a-fifo.crontab"), 0o644); nil != fifoErr {
        t.Skipf("this platform has no fifo: %v", fifoErr)
    }

    completed := make(chan error, 1)
    go func() {
        _, runErr := runGenerateCommand(
            t,
            []clicontract.Command{newFakeCommandWithSchedule("job:probe", &testSchedule{Minute: "0", Hour: "*"})},
            []string{
                "--out", filepath.Join(directory, "current.crontab"),
                "--logs-directory", directory,
                "--binary", "/usr/bin/app",
                "--user", "root",
                "--prune",
            },
        )
        completed <- runErr
    }()

    select {
    case runErr := <-completed:
        if nil != runErr {
            t.Fatalf("the fifo must be skipped, not fail the run: %v", runErr)
        }
    case <-time.After(10 * time.Second):
        t.Fatal("the generator is wedged opening the fifo")
    }
}

//go:build unix

package cron

import (
    "fmt"
    "os"
    "path/filepath"
    "syscall"
    "testing"

    clicontract "github.com/precision-soft/melody/v4/cli/contract"
)

func TestGenerateCommand_CreatesItsDirectoriesUnderTheConfiguredDirectoryMode(t *testing.T) {
    previousMask := syscall.Umask(0)
    defer syscall.Umask(previousMask)

    base := t.TempDir()
    configuration := buildConfigurationFromFakeCommands([]clicontract.Command{newFakeCommandWithConfig("reports:daily", EntryConfig{Schedule: &Schedule{Minute: "0"}, LogFileName: "nested/reports.log"})})

    for _, mode := range []os.FileMode{0o750, 0o711} {
        directory := filepath.Join(base, fmt.Sprintf("%o", uint32(mode)))
        generator, _ := resolveGeneratorConfig(GeneratorConfig{DirectoryMode: mode})

        _, runErr := dispatchGenerateCommand(newGenerateCommand(configuration, nil, generator), nil, []string{"--out=" + filepath.Join(directory, "cron.d", "app"), "--logs-directory=" + filepath.Join(directory, "logs"), "--user=deploy", "--binary=/usr/local/bin/app"})
        if nil != runErr {
            t.Fatalf("%#o: unexpected error: %v", uint32(mode), runErr)
        }

        for _, created := range []string{filepath.Join(directory, "cron.d"), filepath.Join(directory, "logs"), filepath.Join(directory, "logs", "nested")} {
            info, statErr := os.Stat(created)
            if nil != statErr || mode != info.Mode().Perm() {
                t.Fatalf("expected %s created at %#o, got %v, %v", created, uint32(mode), info, statErr)
            }
        }
    }
}

func TestProcessUmask_ReadsTheUmaskOfTheProcess(t *testing.T) {
    current := syscall.Umask(0o027)
    defer syscall.Umask(current)

    if _, statErr := os.Stat("/proc/self/status"); nil != statErr {
        t.Skip("no /proc on this host")
    }

    if os.FileMode(0o027) != processUmask() {
        t.Fatalf("expected the umask 0027 read, got %o", processUmask())
    }
}

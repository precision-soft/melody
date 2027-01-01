package livesuite

import (
    "os"
    "os/exec"
    "path/filepath"
    "strings"
    "testing"
)

func runLiveSuite(t *testing.T, source string, skipList string) (string, error) {
    t.Helper()

    directory := t.TempDir()
    for name, content := range map[string]string{
        "go.mod":        "module probe\n\ngo 1.26\n",
        "probe_test.go": "package probe\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\nvar _ = os.Stdout\n\n" + source,
        "skip.list":     skipList,
    } {
        if writeErr := os.WriteFile(filepath.Join(directory, name), []byte(content), 0o644); nil != writeErr {
            t.Fatal(writeErr)
        }
    }

    script, scriptErr := filepath.Abs("../../live-suite.sh")
    if nil != scriptErr {
        t.Fatal(scriptErr)
    }

    command := exec.Command("bash", script)
    command.Dir = directory
    command.Env = append(os.Environ(), "GOWORK=off", "MELODY_LIVE_SKIP_LIST="+filepath.Join(directory, "skip.list"))
    output, runErr := command.CombinedOutput()

    return string(output), runErr
}

func TestLiveSuite_FailsOnASkipNobodyListed(t *testing.T) {
    const passing = "func TestPasses(t *testing.T) {}\n"
    const skipping = "func TestSkips(t *testing.T) { t.Skip(\"no backend\") }\n"
    const nested = "func TestNested(t *testing.T) { t.Run(\"inner\", func(t *testing.T) { t.Skip(\"no backend\") }) }\n"

    for name, testCase := range map[string]struct {
        source   string
        skipList string
        passes   bool
        says     string
    }{
        "nothing skipped":            {passing, "", true, "1 passed, 0 skipped"},
        "an unlisted skip":           {passing + skipping, "", false, "TestSkips"},
        "an unlisted nested skip":    {passing + nested, "", false, "TestNested/inner"},
        "a listed skip":              {passing + skipping, "TestSkips the platform has no such thing\n", true, "1 passed, 1 skipped"},
        "a listed skip, no reason":   {passing + skipping, "TestSkips\n", false, "TestSkips"},
        "a listed name's namesake":   {passing + skipping, "TestSkipsMore a reason\n", false, "TestSkips"},
        "every test skipped":         {skipping, "TestSkips a reason\n", false, "proved nothing"},
        "a skip after a cleanup's text": {passing + "func TestSkips(t *testing.T) { t.Cleanup(func() { os.Stdout.WriteString(\"tail\") }); t.Skip(\"x\") }\n", "", false, "TestSkips"},
        "a pass after an unfinished line": {"func TestPrints(t *testing.T) { os.Stdout.WriteString(\"tail\") }\n", "", true, "1 passed, 0 skipped"},
        "a failure keeps its output": {"func TestFails(t *testing.T) { t.Fatal(\"the cause\") }\n", "", false, "the cause"},
    } {
        t.Run(name, func(t *testing.T) {
            output, runErr := runLiveSuite(t, testCase.source, testCase.skipList)
            if testCase.passes != (nil == runErr) || false == strings.Contains(output, testCase.says) {
                t.Fatalf("expected pass %v and %q, got %v:\n%s", testCase.passes, testCase.says, runErr, output)
            }
        })
    }
}

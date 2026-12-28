package main

import (
    "os"
    "os/exec"
    "path/filepath"
    "strings"
    "testing"
)

func repositoryRoot(t *testing.T) string {
    t.Helper()

    root, rootErr := filepath.Abs("../../../..")
    if nil != rootErr {
        t.Fatal(rootErr)
    }

    return root
}

func runInApplication(t *testing.T, directory string, arguments ...string) (string, error) {
    t.Helper()

    command := exec.Command("go", arguments...)
    command.Dir = directory
    command.Env = append(os.Environ(), "GOWORK="+filepath.Join(directory, "go.work"), "GOFLAGS=")
    output, runErr := command.CombinedOutput()

    return string(output), runErr
}

func TestGuides_EveryApplicationCompilesAndItsTestsPass(t *testing.T) {
    root := repositoryRoot(t)
    guides, readErr := readGuides(filepath.Join(root, guideDirectory))
    if nil != readErr {
        t.Fatal(readErr)
    }

    for _, current := range guides {
        t.Run(current.name, func(t *testing.T) {
            directory := t.TempDir()
            if writeErr := writeApplication(directory, guides, current.name); nil != writeErr {
                t.Fatal(writeErr)
            }
            if workspaceErr := writeWorkspace(directory, root); nil != workspaceErr {
                t.Fatal(workspaceErr)
            }

            localSettings := filepath.Join(directory, ".env.local")
            if writeErr := os.WriteFile(localSettings, []byte("MELODY_ENV=the-machine-of-the-reader\n"), 0o600); nil != writeErr {
                t.Fatal(writeErr)
            }

            if output, vetErr := runInApplication(t, directory, "vet", "./..."); nil != vetErr {
                t.Fatalf("the guide's application does not compile: %v\n%s", vetErr, output)
            }
            if output, testErr := runInApplication(t, directory, "test", "-count=1", "./..."); nil != testErr {
                t.Fatalf("the guide's tests fail: %v\n%s", testErr, output)
            }
        })
    }
}

func TestParseGuide_ReadsTheFilesAReaderCreates(t *testing.T) {
    parsed, parseErr := parseGuide("A.md", "# Title\n\nDescription.\n\nCreate `rate/service.go`:\n\n```go\npackage rate\n```\n\nRun it:\n\n```bash\ngo run .\n```\n")
    if nil != parseErr {
        t.Fatal(parseErr)
    }
    if 1 != len(parsed.files) || "rate/service.go" != parsed.files[0].path || "package rate\n" != parsed.files[0].content {
        t.Fatalf("unexpected files: %+v", parsed.files)
    }
}

func TestParseGuide_Refuses(t *testing.T) {
    cases := map[string][2]string{
        "a go block without a file":     {"# Title\n\nDescription.\n\n```go\npackage a\n```\n", "ends with its file"},
        "a file from an earlier block":  {"# Title\n\nDescription.\n\nCreate `a.go`:\n\n```go\npackage a\n```\n\n```go\npackage b\n```\n", "ends with its file"},
        "a go block with a title":       {"# Title\n\nDescription.\n\n```go title\npackage a\n```\n", "ends with its file"},
        "a start that links no guide":   {"# Title\n\nDescription.\n\nStart from the application of the first guide.\n", "Start from"},
        "a start with a link elsewhere": {"# Title\n\nDescription.\n\nStart from [A](A.md) and [B](b.md).\n", "Start from"},
        "a second title":                {"# Title\n\nDescription.\n\n# Other\n", "one # heading"},
        "no title":                      {"Title\n\nDescription.\n", "opens with its title"},
        "no description":                {"# Title\n\n## Section\n", "description"},
        "a path outside the application": {"# Title\n\nDescription.\n\nCreate `../a.go`:\n\n```go\npackage a\n```\n", "outside the application"},
        "a block gofmt would rewrite":   {"# Title\n\nDescription.\n\nCreate `a.go`:\n\n```go\npackage a\n\nfunc a() {\n    return\n}\n```\n", "gofmt"},
        "a block that is no go":         {"# Title\n\nDescription.\n\nCreate `a.go`:\n\n```go\nfunc {\n```\n", "expected"},
        "a block left open":             {"# Title\n\nDescription.\n\nCreate `a.go`:\n\n```go\npackage a\n", "not closed"},
    }

    for name, testCase := range cases {
        t.Run(name, func(t *testing.T) {
            _, parseErr := parseGuide("A.md", testCase[0])
            if nil == parseErr || false == strings.Contains(parseErr.Error(), testCase[1]) {
                t.Fatalf("expected %q, got %v", testCase[1], parseErr)
            }
        })
    }
}

func TestWriteApplication_TakesTheBasesOfAGuideAndOnlyTheFolderItNames(t *testing.T) {
    guides := []guide{}
    for name, content := range map[string]string{
        baseGuideFileName: "# Title\n\nDescription.\n\nCreate `main.go`:\n\n```go\npackage main\n```\n",
        "A.md":            "# Title\n\nDescription.\n\nCreate `mail/a.go`:\n\n```go\npackage mail\n```\n\nCreate `a_test.go`:\n\n```go\npackage main\n```\n",
        "B.md":            "# Title\n\nDescription.\n\nStart from [First](INSTALLATION.md) and add the `mail` folder of [A](A.md).\n",
    } {
        parsed, parseErr := parseGuide(name, content)
        if nil != parseErr {
            t.Fatal(parseErr)
        }
        guides = append(guides, parsed)
    }

    directory := t.TempDir()
    if writeErr := writeApplication(directory, guides, "B.md"); nil != writeErr {
        t.Fatal(writeErr)
    }

    for path, isExpected := range map[string]bool{"main.go": true, "mail/a.go": true, "a_test.go": false} {
        if _, statErr := os.Stat(filepath.Join(directory, path)); isExpected != (nil == statErr) {
            t.Fatalf("expected %s written: %v, got %v", path, isExpected, statErr)
        }
    }
}

func TestReadGuides_RefusesAnIndexThatDisagreesWithTheFiles(t *testing.T) {
    cases := map[string][2]string{
        "a guide left out":    {"# Guides\n\n1. [A](A.md)\n", "leaves out B.md"},
        "a guide listed twice": {"# Guides\n\n1. [A](A.md)\n2. [A](A.md)\n3. [B](B.md)\n", "listed twice"},
        "a missing guide":     {"# Guides\n\n1. [A](A.md)\n2. [B](B.md)\n3. [C](C.md)\n", "C.md is listed twice or does not exist"},
        "an empty order":      {"# Guides\n", "lists no guide"},
    }

    for name, testCase := range cases {
        t.Run(name, func(t *testing.T) {
            directory := t.TempDir()
            for fileName, content := range map[string]string{indexFileName: testCase[0], "A.md": "# A\n\nText.\n", "B.md": "# B\n\nText.\n"} {
                if writeErr := os.WriteFile(filepath.Join(directory, fileName), []byte(content), 0o644); nil != writeErr {
                    t.Fatal(writeErr)
                }
            }

            _, readErr := readGuides(directory)
            if nil == readErr || false == strings.Contains(readErr.Error(), testCase[1]) {
                t.Fatalf("expected %q, got %v", testCase[1], readErr)
            }
        })
    }
}

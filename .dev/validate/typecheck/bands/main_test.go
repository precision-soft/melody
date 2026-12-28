package bands

import (
    "bytes"
    "errors"
    "io/fs"
    "os"
    "os/exec"
    "path/filepath"
    "regexp"
    "strconv"
    "strings"
    "testing"
)

type defect struct {
    plant    func(t *testing.T, root string)
    expected string
}

type corpus struct {
    summary string
    floors  []int
}

type band struct {
    script  string
    defects map[string]defect
    corpora []corpus
}

func createFile(t *testing.T, root string, path string, content string) {
    t.Helper()

    file, openErr := os.OpenFile(filepath.Join(root, path), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
    if nil != openErr {
        t.Fatal(openErr)
    }
    _, writeErr := file.WriteString(content)
    if joinedErr := errors.Join(writeErr, file.Close()); nil != joinedErr {
        t.Fatal(joinedErr)
    }
}

func replaceInFile(t *testing.T, root string, path string, pattern string, replacement string) {
    t.Helper()

    content, readErr := os.ReadFile(filepath.Join(root, path))
    if nil != readErr {
        t.Fatal(readErr)
    }
    position := regexp.MustCompile(pattern).FindIndex(content)
    if nil == position {
        t.Fatalf("%s holds nothing that matches %s", path, pattern)
    }
    replaced := string(content[:position[0]]) + replacement + string(content[position[1]:])
    if writeErr := os.WriteFile(filepath.Join(root, path), []byte(replaced), 0o600); nil != writeErr {
        t.Fatal(writeErr)
    }
}

func appendToFile(t *testing.T, root string, path string, content string) {
    t.Helper()

    replaceInFile(t, root, path, `\z`, content)
}

var bandList = []band{
    {
        script: "documentation.sh",
        defects: map[string]defect{
            "a symbol the first major documents and the third declares undocumented": {
                plant: func(t *testing.T, root string) {
                    appendToFile(t, root, ".documentation/package/CLOCK.md", "\n- `PlantedPackageGap`\n")
                    createFile(t, root, "v3/clock/planted_gap.go", "package clock\n\nfunc PlantedPackageGap() {}\n")
                },
                expected: "gap  CLOCK.md: v3 declares PlantedPackageGap in v3/clock/planted_gap.go",
            },
            "a symbol one major of an integration documents and another declares undocumented": {
                plant: func(t *testing.T, root string) {
                    appendToFile(t, root, "integrations/rueidis/README.md", "\n- [`PlantedBindingGap`](./planted_gap.go)\n")
                    createFile(t, root, "integrations/rueidis/v4/planted_gap.go", "package rueidis\n\nfunc PlantedBindingGap() {}\n")
                },
                expected: "gap  integrations/rueidis/README.md: v4 declares PlantedBindingGap in integrations/rueidis/v4/planted_gap.go",
            },
            "a history clause in a comment of the fourth major": {
                plant: func(t *testing.T, root string) {
                    createFile(t, root, "v4/clock/planted_history.go", "package clock\n\n/* the clock used to stop */\n")
                },
                expected: "history  v4/clock/planted_history.go: 1 history clause(s)",
            },
            "a history clause in a comment of the second major": {
                plant: func(t *testing.T, root string) {
                    createFile(t, root, "v2/clock/planted_history.go", "package clock\n\n// the clock no longer stops\n")
                },
                expected: "history  v2/clock/planted_history.go: 1 history clause(s)",
            },
        },
        corpora: []corpus{
            {`checked (\d+) symbol/major pairs across (\d+) package documents and (\d+) integration bindings`, []int{5400, 21, 34}},
            {`read the comments of (\d+) file\(s\) of the third and fourth majors`, []int{3400}},
            {`read the comments of (\d+) file\(s\) of the first and second majors`, []int{1820}},
        },
    },
    {
        script: "parity.sh",
        defects: map[string]defect{
            "an exported function the first major alone declares": {
                plant: func(t *testing.T, root string) {
                    createFile(t, root, "clock/planted_symbol.go", "package clock\n\nfunc PlantedFirstMajorOnly() {}\n")
                    createFile(t, root, "v2/clock/planted_symbol.go", "package clock\n")
                },
                expected: "diverged symbol-source  .: clock.PlantedFirstMajorOnly\n",
            },
            "a body that differs": {
                plant: func(t *testing.T, root string) {
                    createFile(t, root, "clock/planted_body.go", "package clock\n\nfunc plantedBody() int { return 1 }\n")
                    createFile(t, root, "v2/clock/planted_body.go", "package clock\n\nfunc plantedBody() int { return 2 }\n")
                },
                expected: "diverged text  .: clock/planted_body.go\n",
            },
            "a test the second major lacks": {
                plant: func(t *testing.T, root string) {
                    createFile(t, root, "integrations/cron/planted_test.go", "package cron\n\nfunc TestPlantedFirstMajorOnly(t *testing.T) {}\n")
                },
                expected: "diverged test-source  integrations/cron: .TestPlantedFirstMajorOnly\n",
            },
            "a test that moved to another file": {
                plant: func(t *testing.T, root string) {
                    createFile(t, root, "clock/planted_here_test.go", "package clock\n\nfunc TestPlantedMoved(t *testing.T) {}\n")
                    createFile(t, root, "v2/clock/planted_there_test.go", "package clock\n\nfunc TestPlantedMoved(t *testing.T) {}\n")
                },
                expected: "diverged test-moved  .: clock.TestPlantedMoved clock/planted_here_test.go -> clock/planted_there_test.go\n",
            },
            "a heading the first major lacks": {
                plant: func(t *testing.T, root string) {
                    appendToFile(t, root, "v2/.documentation/package/CLOCK.md", "\n## Planted heading\n")
                },
                expected: "diverged document-target  .: package/CLOCK.md ## Planted heading\n",
            },
            "a module the second major alone requires": {
                plant: func(t *testing.T, root string) {
                    appendToFile(t, root, "integrations/cron/v2/go.mod", "\nrequire example.invalid/planted v1.0.0\n")
                },
                expected: "diverged dependency-target  integrations/cron: example.invalid/planted\n",
            },
        },
        corpora: []corpus{
            {`compared (\d+) file pairs, (\d+) exported symbols and (\d+) test names across (\d+) module pairs`, []int{720, 1720, 4000, 7}},
        },
    },
    {
        script: "citation.sh",
        defects: map[string]defect{
            "a link to a file that is gone": {
                plant: func(t *testing.T, root string) {
                    appendToFile(t, root, "v4/.documentation/UPGRADE.md", "\nSee [the planted guide](./PLANTED-GONE.md).\n")
                },
                expected: "unrecorded link  v4: v4/.documentation/PLANTED-GONE.md\n",
            },
            "a cited symbol that is gone": {
                plant: func(t *testing.T, root string) {
                    appendToFile(t, root, "integrations/cron/v2/README.md", "\nCall `cron.PlantedGone`.\n")
                },
                expected: "unrecorded symbol  v2: integrations/cron/v2/README.md:cron.PlantedGone\n",
            },
            "a symbol linked to a file that does not declare it": {
                plant: func(t *testing.T, root string) {
                    createFile(t, root, "v3/clock/planted_elsewhere.go", "package clock\n\nfunc PlantedElsewhere() {}\n")
                    createFile(t, root, "v3/clock/planted_linked.go", "package clock\n")
                    appendToFile(t, root, "v3/README.md", "\nCall [`PlantedElsewhere`](./clock/planted_linked.go).\n")
                },
                expected: "unrecorded linked  v3: PlantedElsewhere -> v3/clock/planted_linked.go\n",
            },
        },
        corpora: []corpus{
            {`(\d+) document\(s\) across (\d+) major\(s\): (\d+) qualified citation\(s\), (\d+) linked citation\(s\), (\d+) link target\(s\)`, []int{208, 4, 3400, 7200, 2260}},
        },
    },
    {
        script: "changelog.sh",
        defects: map[string]defect{
            "a section opened twice": {
                plant: func(t *testing.T, root string) {
                    appendToFile(t, root, "v3/CHANGELOG.md", "\n## [v0.0.1] planted\n\n### Fixed\n\n- one\n\n### Fixed\n\n- two\n")
                },
                expected: "unrecorded duplicate  v3: v3/CHANGELOG.md [v0.0.1] planted: ### Fixed is opened again",
            },
            "sections out of order": {
                plant: func(t *testing.T, root string) {
                    appendToFile(t, root, "integrations/cron/CHANGELOG.md", "\n## [v0.0.1] planted\n\n### Fixed\n\n- one\n\n### Added\n\n- two\n")
                },
                expected: "unrecorded order  v1: integrations/cron/CHANGELOG.md [v0.0.1] planted: ### Fixed stands before ### Added\n",
            },
            "a build version behind its changelog": {
                plant: func(t *testing.T, root string) {
                    replaceInFile(t, root, "v4/version/version.go", `(?m)^var buildVersion = ".*"$`, `var buildVersion = "v0.0.1"`)
                },
                expected: "build-version  v4/version/version.go says v0.0.1 and the newest release of v4/CHANGELOG.md is ",
            },
            "an entry two majors file under different sections": {
                plant: func(t *testing.T, root string) {
                    replaceInFile(t, root, "CHANGELOG.md", `(?m)^## `, "## [Unreleased]\n\n### Added\n\n- the planted entry\n\n## ")
                    replaceInFile(t, root, "v2/CHANGELOG.md", `(?m)^## `, "## [Unreleased]\n\n### Fixed\n\n- the planted entry\n\n## ")
                },
                expected: "cross-major  .: v1 files it under ### Added and v2 under ### Fixed: the planted entry\n",
            },
        },
        corpora: []corpus{
            {`(\d+) changelog\(s\): (\d+) block\(s\), (\d+) section\(s\), (\d+) entr\(ies\)`, []int{38, 370, 620, 6200}},
        },
    },
}

func runGit(t *testing.T, directory string, environment []string, arguments ...string) string {
    t.Helper()

    command := exec.Command("git", arguments...)
    command.Dir = directory
    command.Env = environment
    var errorOutput bytes.Buffer
    command.Stderr = &errorOutput
    output, runErr := command.Output()
    if nil != runErr {
        t.Fatalf("git %s: %v\n%s", arguments[0], runErr, errorOutput.String())
    }

    return string(output)
}

func copyEnvironment() []string {
    environment := []string{}
    for _, variable := range os.Environ() {
        if false == strings.HasPrefix(variable, "GIT_") && false == strings.HasPrefix(variable, "TERM=") {
            environment = append(environment, variable)
        }
    }

    return append(environment, "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1", "TERM=dumb")
}

func copyRepository(t *testing.T) string {
    t.Helper()

    source, sourceErr := filepath.Abs("../../../..")
    if nil != sourceErr {
        t.Fatal(sourceErr)
    }
    copied := t.TempDir()

    listed := runGit(t, source, os.Environ(), "ls-files", "-z", "--cached", "--others", "--exclude-standard")
    for _, path := range strings.Split(strings.TrimSuffix(listed, "\x00"), "\x00") {
        content, readErr := os.ReadFile(filepath.Join(source, path))
        if true == errors.Is(readErr, fs.ErrNotExist) {
            continue
        }
        if nil != readErr {
            t.Fatal(readErr)
        }
        target := filepath.Join(copied, path)
        if directoryErr := os.MkdirAll(filepath.Dir(target), 0o700); nil != directoryErr {
            t.Fatal(directoryErr)
        }
        if writeErr := os.WriteFile(target, content, 0o600); nil != writeErr {
            t.Fatal(writeErr)
        }
    }

    return copied
}

func requireCorpus(t *testing.T, output string, expected corpus) {
    t.Helper()

    figures := regexp.MustCompile(expected.summary).FindStringSubmatch(output)
    if nil == figures {
        t.Errorf("the band printed no summary that matches %s", expected.summary)

        return
    }
    for index, floor := range expected.floors {
        figure, figureErr := strconv.Atoi(figures[index+1])
        if nil != figureErr {
            t.Fatal(figureErr)
        }
        if floor > figure {
            t.Errorf("the band read %d where it is held to %d: %s", figure, floor, figures[0])
        }
    }
}

func TestBands_NameEveryPlantedDefectAndReadTheirWholeCorpus(t *testing.T) {
    root := copyRepository(t)
    environment := copyEnvironment()

    for _, current := range bandList {
        for _, planted := range current.defects {
            planted.plant(t, root)
        }
    }
    runGit(t, root, environment, "init", "--quiet")
    runGit(t, root, environment, "add", "--force", "--all")

    for _, current := range bandList {
        t.Run(current.script, func(t *testing.T) {
            t.Parallel()

            command := exec.Command("bash", filepath.Join(root, ".dev/validate", current.script))
            command.Dir = root
            command.Env = environment
            rawOutput, runErr := command.CombinedOutput()
            output := string(rawOutput)

            var exitErr *exec.ExitError
            if false == errors.As(runErr, &exitErr) {
                t.Errorf("expected the band to fail, got %v", runErr)
            }
            for name, planted := range current.defects {
                if false == strings.Contains(output, planted.expected) {
                    t.Errorf("the band does not name %s: expected %q", name, planted.expected)
                }
            }
            for _, expected := range current.corpora {
                requireCorpus(t, output, expected)
            }
            if true == strings.Contains(output, "command not found") {
                t.Error("the band calls a command that is not installed")
            }
            if true == t.Failed() {
                t.Logf("the band printed:\n%s", output)
            }
        })
    }
}

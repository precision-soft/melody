package main

import (
    "errors"
    "fmt"
    "go/format"
    "os"
    "os/exec"
    "path/filepath"
    "regexp"
    "slices"
    "sort"
    "strings"
)

const (
    guideDirectory    = "v4/.documentation/guide"
    indexFileName     = "README.md"
    baseGuideFileName = "INSTALLATION.md"
    applicationModule = "example.com/shop"
)

var (
    startPattern          = regexp.MustCompile(`(?m)^Start from .*$`)
    baseGuidePattern      = regexp.MustCompile("(?:the `([a-z0-9_/]+)` folder of )?\\[[^\\]]+\\]\\(([A-Z0-9_]+\\.md)\\)")
    introducedFilePattern = regexp.MustCompile("`([A-Za-z0-9_./-]+)`:$")
    indexLinkPattern      = regexp.MustCompile(`^\d+\. \[[^\]]+\]\(([A-Z0-9_]+\.md)\)`)
)

type guideFile struct {
    path    string
    content string
}

/* baseGuide is a guide another one starts from, whole or by one of its folders */
type baseGuide struct {
    name   string
    folder string
}

type guide struct {
    name  string
    bases []baseGuide
    files []guideFile
}

/* parseGuide reads the files a guide has its reader create: a fenced block is one when the line before it ends with the file's path in a code span and a colon. A go block that names no file is refused, since nothing would compile it. */
func parseGuide(name string, content string) (guide, error) {
    parsed := guide{name: name}
    refusals := []error{}
    startLine := startPattern.FindString(content)
    for _, matched := range baseGuidePattern.FindAllStringSubmatch(startLine, -1) {
        parsed.bases = append(parsed.bases, baseGuide{name: matched[2], folder: matched[1]})
    }
    if "" != startLine && (0 == len(parsed.bases) || strings.Count(startLine, "](") != len(parsed.bases)) {
        refusals = append(refusals, fmt.Errorf("%s: every link of the \"Start from\" line names a guide, as in [Database](DATABASE.md), and it holds at least one", name))
    }
    lines := strings.Split(content, "\n")

    if false == strings.HasPrefix(lines[0], "# ") {
        refusals = append(refusals, fmt.Errorf("%s:1: a guide opens with its title, one # heading", name))
    }

    if 3 > len(lines) || "" != lines[1] || "" == lines[2] || true == strings.ContainsAny(lines[2][:1], "#`|->[") {
        refusals = append(refusals, fmt.Errorf("%s:3: the paragraph under the title is the guide's description", name))
    }

    introduction := ""
    for index := 0; index < len(lines); index++ {
        line := lines[index]

        if false == strings.HasPrefix(line, "```") {
            if 0 < index && true == strings.HasPrefix(line, "# ") {
                refusals = append(refusals, fmt.Errorf("%s:%d: a guide holds one # heading", name, index+1))
            }

            if "" != strings.TrimSpace(line) {
                introduction = line
            }

            continue
        }

        openedAt := index
        language := strings.TrimPrefix(line, "```")
        block := []string{}
        for index++; index < len(lines) && "```" != lines[index]; index++ {
            block = append(block, lines[index])
        }

        if len(lines) == index {
            refusals = append(refusals, fmt.Errorf("%s:%d: the block is not closed", name, openedAt+1))
            break
        }

        matched := introducedFilePattern.FindStringSubmatch(introduction)
        introduction = ""
        if nil == matched {
            if fields := strings.Fields(language); 0 < len(fields) && ("go" == fields[0] || "golang" == fields[0]) {
                refusals = append(refusals, fmt.Errorf("%s:%d: the line before a go block ends with its file, as in `main.go`:", name, openedAt+1))
            }

            continue
        }

        if false == filepath.IsLocal(matched[1]) {
            refusals = append(refusals, fmt.Errorf("%s:%d: %s is outside the application", name, openedAt+1, matched[1]))
            continue
        }

        content := strings.Join(block, "\n") + "\n"
        if ".go" == filepath.Ext(matched[1]) {
            formatted, formatErr := format.Source([]byte(content))
            if nil != formatErr {
                refusals = append(refusals, fmt.Errorf("%s:%d: %w", name, openedAt+1, formatErr))
                continue
            }
            if string(formatted) != content {
                refusals = append(refusals, fmt.Errorf("%s:%d: %s is not written as gofmt writes it", name, openedAt+1, matched[1]))
            }
        }

        parsed.files = append(parsed.files, guideFile{path: matched[1], content: content})
    }

    return parsed, errors.Join(refusals...)
}

/* readGuides answers the guides in the order the index lists them, and refuses a file the index leaves out */
func readGuides(directory string) ([]guide, error) {
    index, readErr := os.ReadFile(filepath.Join(directory, indexFileName))
    if nil != readErr {
        return nil, readErr
    }

    entries, listErr := filepath.Glob(filepath.Join(directory, "*.md"))
    if nil != listErr {
        return nil, listErr
    }

    unlisted := map[string]bool{}
    for _, entry := range entries {
        unlisted[filepath.Base(entry)] = true
    }
    delete(unlisted, indexFileName)

    guides := []guide{}
    refusals := []error{}
    for _, line := range strings.Split(string(index), "\n") {
        matched := indexLinkPattern.FindStringSubmatch(line)
        if nil == matched {
            continue
        }

        if false == unlisted[matched[1]] {
            refusals = append(refusals, fmt.Errorf("%s: %s is listed twice or does not exist", indexFileName, matched[1]))
            continue
        }
        delete(unlisted, matched[1])

        content, contentErr := os.ReadFile(filepath.Join(directory, matched[1]))
        if nil != contentErr {
            return nil, contentErr
        }

        parsed, parseErr := parseGuide(matched[1], string(content))
        if nil != parseErr {
            refusals = append(refusals, parseErr)
        }
        guides = append(guides, parsed)
    }

    names := []string{}
    for name := range unlisted {
        names = append(names, name)
    }
    sort.Strings(names)
    for _, name := range names {
        refusals = append(refusals, fmt.Errorf("%s: the reading order leaves out %s", indexFileName, name))
    }

    if 0 == len(guides) {
        refusals = append(refusals, fmt.Errorf("%s: the reading order lists no guide", indexFileName))
    }

    return guides, errors.Join(refusals...)
}

/* writeApplication writes the application a reader holds at the end of a guide: the files of the guides it starts from, then its own */
func writeApplication(directory string, guides []guide, name string) error {
    return writeGuide(directory, guides, baseGuide{name: name}, map[baseGuide]bool{})
}

func writeGuide(directory string, guides []guide, wanted baseGuide, written map[baseGuide]bool) error {
    if true == written[wanted] {
        return nil
    }
    written[wanted] = true

    position := slices.IndexFunc(guides, func(current guide) bool {
        return wanted.name == current.name
    })
    if -1 == position {
        return fmt.Errorf("no guide is named %s", wanted.name)
    }

    bases := guides[position].bases
    if 0 == len(bases) {
        bases = []baseGuide{{name: baseGuideFileName}}
    }
    for _, base := range bases {
        if baseErr := writeGuide(directory, guides, base, written); nil != baseErr {
            return baseErr
        }
    }

    for _, file := range guides[position].files {
        if "" != wanted.folder && false == strings.HasPrefix(file.path, wanted.folder+"/") {
            continue
        }

        path := filepath.Join(directory, filepath.FromSlash(file.path))
        if directoryErr := os.MkdirAll(filepath.Dir(path), 0o755); nil != directoryErr {
            return directoryErr
        }
        if writeErr := os.WriteFile(path, []byte(file.content), 0o644); nil != writeErr {
            return writeErr
        }
    }

    return nil
}

/* writeWorkspace joins the application to the repository's own modules, so a guide is held to the code beside it and not to the last release */
func writeWorkspace(directory string, repository string) error {
    modules, listErr := exec.Command("git", "-C", repository, "ls-files", "--", "v4/go.mod", "integrations/*/v4/go.mod").Output()
    if nil != listErr {
        return fmt.Errorf("the repository's modules could not be listed: %w", listErr)
    }

    workspace := "go 1.26.0\n\nuse (\n    .\n"
    for _, module := range strings.Fields(string(modules)) {
        workspace += "    " + filepath.Join(repository, filepath.Dir(module)) + "\n"
    }
    workspace += ")\n"

    if writeErr := os.WriteFile(filepath.Join(directory, "go.work"), []byte(workspace), 0o644); nil != writeErr {
        return writeErr
    }

    return os.WriteFile(filepath.Join(directory, "go.mod"), []byte("module "+applicationModule+"\n\ngo 1.26.0\n"), 0o644)
}

func main() {
    if 4 != len(os.Args) {
        fmt.Fprintln(os.Stderr, "usage: guide <guide directory> <GUIDE.md> <output directory>")
        os.Exit(2)
    }

    guides, readErr := readGuides(os.Args[1])
    if nil == readErr {
        readErr = writeApplication(os.Args[3], guides, os.Args[2])
    }
    if nil != readErr {
        fmt.Fprintln(os.Stderr, readErr)
        os.Exit(1)
    }
}

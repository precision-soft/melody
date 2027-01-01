package main

import (
    "bytes"
    "encoding/json"
    "errors"
    "flag"
    "fmt"
    "io"
    "net/http"
    "os"
    "os/exec"
    "path/filepath"
    "sort"
    "strings"
    "time"

    "golang.org/x/mod/modfile"
    "golang.org/x/mod/semver"
)

const (
    defaultDatabaseUrl = "https://vuln.go.dev"

    /* the one format go list prints a built package's module in: path, version, and the replacement's path and version when a replace directive answers */
    listFormat = "{{with .Module}}{{.Path}}\t{{.Version}}\t{{with .Replace}}{{.Path}}\t{{.Version}}{{end}}{{end}}"

    protocolScanned = "SCANNED"
    protocolHit     = "HIT"
    protocolError   = "ERROR"

    /* the pause before the one retry of a database read */
    defaultRetryDelay = 2 * time.Second
)

/* platformList is every platform a module's build is read for, each as its native build with cgo on, the hits judged on their union: one per operating system, the six pairs of linux, darwin and windows on amd64 and arm64 costing more than three times one platform's run */
var platformList = []string{"linux/amd64", "darwin/arm64", "windows/amd64"}

/* errScratchModuleLifted marks a go list that rewrote a requirement of the alternate go.mod, so the versions it listed are not the ones the module pins */
var errScratchModuleLifted = errors.New("go list changed a requirement of the alternate go.mod")

/* builtModule is one module a package of the scanned module's build, its tests included, comes from: the identity the vulnerability database knows it by, its replacement's when a replace directive names another module version, and the platforms whose build takes it, empty when every platform's does */
type builtModule struct {
    Path         string
    Version      string
    PlatformList []string
}

/* hit is one built module whose version falls inside the affected range of one advisory, with the lowest version that closes the range, empty when none does, and the platforms whose build takes it, empty when every platform's does */
type hit struct {
    Path         string
    Version      string
    AdvisoryId   string
    FixedVersion string
    PlatformList []string
}

/* moduleVersion is a built module's identity, the key its platforms are gathered under */
type moduleVersion struct {
    path    string
    version string
}

/* indexEntry is one module of the database's index: every advisory naming it, with the latest version that fixes it when one does */
type indexEntry struct {
    Path  string `json:"path"`
    Vulns []struct {
        Id    string `json:"id"`
        Fixed string `json:"fixed"`
    } `json:"vulns"`
}

/* advisory is the part of an OSV entry the band reads: the affected ranges per module, and the withdrawal that retires the entry */
type advisory struct {
    Id        string `json:"id"`
    Withdrawn string `json:"withdrawn"`
    Affected  []struct {
        Package struct {
            Name      string `json:"name"`
            Ecosystem string `json:"ecosystem"`
        } `json:"package"`
        Ranges []struct {
            Type   string `json:"type"`
            Events []struct {
                Introduced string `json:"introduced"`
                Fixed      string `json:"fixed"`
            } `json:"events"`
        } `json:"ranges"`
    } `json:"affected"`
}

/* database reads the vulnerability database over http, the index once and every advisory at most once */
type database struct {
    baseUrl       string
    client        *http.Client
    retryDelay    time.Duration
    indexMap      map[string]indexEntry
    advisoryCache map[string]*advisory
}

/* main lists, for every module directory named after the flags, the modules its packages and its tests are built from with the workspace off and the unreleased local modules replaced by their directories, and prints every one whose version an advisory of the database affects. Each line names the scanned module first: SCANNED with the number of built modules, HIT with the module, its version, the advisory, the fixed version and the platforms that alone build it, ERROR with the cause. A database that cannot be read, after one retry, ends the run with exit 2: the band fails closed. */
func main() {
    rootDirectory := flag.String("root", "", "the repository root the module directories are relative to")
    releasedFile := flag.String("released", "", "a file listing, one per line, the module paths a tag has released; every other local module is replaced by its directory")
    scratchDirectory := flag.String("scratch", "", "the directory the alternate go.mod and go.sum of every scanned module are written to")
    databaseUrl := flag.String("database", defaultDatabaseUrl, "the vulnerability database")
    flag.Parse()

    if "" == *rootDirectory || "" == *releasedFile || "" == *scratchDirectory || 0 == flag.NArg() {
        fmt.Fprintln(os.Stderr, "usage: vulnmodule -root DIR -released FILE -scratch DIR [-database URL] MODULE_DIR...")
        os.Exit(2)
    }

    releasedContent, readErr := os.ReadFile(*releasedFile)
    if nil != readErr {
        fmt.Fprintf(os.Stderr, "read the released module list: %v\n", readErr)
        os.Exit(2)
    }
    releasedPathSet := map[string]bool{}
    for _, line := range strings.Split(string(releasedContent), "\n") {
        if "" != strings.TrimSpace(line) {
            releasedPathSet[strings.TrimSpace(line)] = true
        }
    }

    localReplaceMap, localErr := readLocalModuleMap(*rootDirectory, flag.Args())
    if nil != localErr {
        fmt.Fprintf(os.Stderr, "read the local modules: %v\n", localErr)
        os.Exit(2)
    }
    for modulePath := range localReplaceMap {
        if true == releasedPathSet[modulePath] {
            delete(localReplaceMap, modulePath)
        }
    }

    vulnerabilityDatabase := newDatabase(*databaseUrl)
    if loadErr := vulnerabilityDatabase.loadIndex(); nil != loadErr {
        fmt.Fprintf(os.Stderr, "read the vulnerability database index: %v\n", loadErr)
        os.Exit(2)
    }

    for _, moduleRelativePath := range flag.Args() {
        moduleDirectory := filepath.Join(*rootDirectory, moduleRelativePath)
        builtModuleList, scanErr := listBuiltModules(moduleDirectory, *scratchDirectory, localReplaceMap, nil)
        if nil != scanErr {
            printError(moduleRelativePath, scanErr)

            continue
        }

        hitList, matchErr := vulnerabilityDatabase.match(builtModuleList)
        if nil != matchErr {
            printError(moduleRelativePath, matchErr)

            continue
        }

        for _, moduleHit := range hitList {
            fmt.Printf("%s\t%s\t%s\t%s\t%s\t%s\t%s\n", moduleRelativePath, protocolHit, moduleHit.Path, moduleHit.Version, moduleHit.AdvisoryId, moduleHit.FixedVersion, strings.Join(moduleHit.PlatformList, ","))
        }
        fmt.Printf("%s\t%s\t%d\n", moduleRelativePath, protocolScanned, len(builtModuleList))
    }
}

/* printError prints a module's failure on one protocol line, the cause folded onto it */
func printError(moduleRelativePath string, cause error) {
    fmt.Printf("%s\t%s\t%s\n", moduleRelativePath, protocolError, strings.Join(strings.Fields(cause.Error()), " "))
}

/* readLocalModuleMap maps the module path of every module the repository's go.work uses, and of every scanned module, to its absolute directory */
func readLocalModuleMap(rootDirectory string, moduleRelativePathList []string) (map[string]string, error) {
    directoryList := append([]string{}, moduleRelativePathList...)

    workContent, readErr := os.ReadFile(filepath.Join(rootDirectory, "go.work"))
    if nil == readErr {
        workFile, parseErr := modfile.ParseWork("go.work", workContent, nil)
        if nil != parseErr {
            return nil, parseErr
        }
        for _, use := range workFile.Use {
            directoryList = append(directoryList, use.Path)
        }
    } else if false == errors.Is(readErr, os.ErrNotExist) {
        return nil, readErr
    }

    localModuleMap := map[string]string{}
    for _, directory := range directoryList {
        absoluteDirectory, absoluteErr := filepath.Abs(filepath.Join(rootDirectory, directory))
        if nil != absoluteErr {
            return nil, absoluteErr
        }
        modContent, modErr := os.ReadFile(filepath.Join(absoluteDirectory, "go.mod"))
        if nil != modErr {
            return nil, modErr
        }
        modulePath := modfile.ModulePath(modContent)
        if "" == modulePath {
            return nil, fmt.Errorf("%s/go.mod declares no module path", directory)
        }
        localModuleMap[modulePath] = absoluteDirectory
    }

    return localModuleMap, nil
}

/* listBuiltModules lists the modules the packages of one module and of its tests are built from, the way a consumer requiring it resolves them: the workspace off, the versions its own go.mod pins, and every local module no tag releases replaced by its directory through an alternate go.mod in the scratch directory, so nothing in the module's tree is written. The module itself and every module a local directory replaces are this repository's own and left out. extraEnvironmentList is appended to the environment of the go command. */
func listBuiltModules(moduleDirectory string, scratchDirectory string, localReplaceMap map[string]string, extraEnvironmentList []string) ([]builtModule, error) {
    modContent, readErr := os.ReadFile(filepath.Join(moduleDirectory, "go.mod"))
    if nil != readErr {
        return nil, readErr
    }
    moduleFile, parseErr := modfile.Parse(filepath.Join(moduleDirectory, "go.mod"), modContent, nil)
    if nil != parseErr {
        return nil, parseErr
    }
    if nil == moduleFile.Module {
        return nil, fmt.Errorf("%s/go.mod declares no module path", moduleDirectory)
    }

    replacedPathSet := map[string]bool{}
    for _, replace := range moduleFile.Replace {
        replacedPathSet[replace.Old.Path] = true
    }

    localPathList := make([]string, 0, len(localReplaceMap))
    for modulePath := range localReplaceMap {
        localPathList = append(localPathList, modulePath)
    }
    sort.Strings(localPathList)
    for _, modulePath := range localPathList {
        if moduleFile.Module.Mod.Path == modulePath || true == replacedPathSet[modulePath] {
            continue
        }
        if addErr := moduleFile.AddReplace(modulePath, "", localReplaceMap[modulePath], ""); nil != addErr {
            return nil, addErr
        }
    }

    formattedContent, formatErr := moduleFile.Format()
    if nil != formatErr {
        return nil, formatErr
    }

    /* a module path is unique in the tree, so it names the module's scratch files */
    scratchName := strings.Trim(strings.NewReplacer("/", "_", ".", "_").Replace(moduleFile.Module.Mod.Path), "_")
    scratchModPath, absoluteErr := filepath.Abs(filepath.Join(scratchDirectory, scratchName+".mod"))
    if nil != absoluteErr {
        return nil, absoluteErr
    }
    scratchSumPath := strings.TrimSuffix(scratchModPath, ".mod") + ".sum"
    if mkdirErr := os.MkdirAll(scratchDirectory, 0o755); nil != mkdirErr {
        return nil, mkdirErr
    }
    if writeErr := os.WriteFile(scratchModPath, formattedContent, 0o644); nil != writeErr {
        return nil, writeErr
    }
    sumContent, sumErr := os.ReadFile(filepath.Join(moduleDirectory, "go.sum"))
    if nil != sumErr && false == errors.Is(sumErr, os.ErrNotExist) {
        return nil, sumErr
    }
    if writeErr := os.WriteFile(scratchSumPath, sumContent, 0o644); nil != writeErr {
        return nil, writeErr
    }

    requiredVersionMap := map[string]string{}
    for _, require := range moduleFile.Require {
        requiredVersionMap[require.Mod.Path] = require.Mod.Version
    }

    platformSetMap := map[moduleVersion]map[string]bool{}
    for _, platform := range platformList {
        goos, goarch, _ := strings.Cut(platform, "/")

        command := exec.Command("go", "list", "-modfile="+scratchModPath, "-deps", "-test", "-f", listFormat, "./...")
        command.Dir = moduleDirectory
        command.Env = append(append(os.Environ(), "GOWORK=off", "GOFLAGS=-mod=mod", "GOOS="+goos, "GOARCH="+goarch, "CGO_ENABLED=1"), extraEnvironmentList...)
        var standardError bytes.Buffer
        command.Stderr = &standardError
        output, runErr := command.Output()
        if nil != runErr {
            return nil, fmt.Errorf("go list -deps -test on %s: %v: %s", platform, runErr, lastLines(standardError.String(), 5))
        }

        if liftErr := checkScratchModuleNotLifted(scratchModPath, requiredVersionMap); nil != liftErr {
            return nil, fmt.Errorf("%s: %w", platform, liftErr)
        }

        for _, line := range strings.Split(string(output), "\n") {
            module, built := parseListLine(line)
            if false == built {
                continue
            }
            if nil == platformSetMap[module] {
                platformSetMap[module] = map[string]bool{}
            }
            platformSetMap[module][platform] = true
        }
    }

    builtModuleList := make([]builtModule, 0, len(platformSetMap))
    for module, platformSet := range platformSetMap {
        if false == semver.IsValid(module.version) {
            return nil, fmt.Errorf("go list built %s at %q, which is not a semantic version", module.path, module.version)
        }

        builtPlatformList := []string{}
        if len(platformList) != len(platformSet) {
            for _, platform := range platformList {
                if true == platformSet[platform] {
                    builtPlatformList = append(builtPlatformList, platform)
                }
            }
        }
        builtModuleList = append(builtModuleList, builtModule{Path: module.path, Version: module.version, PlatformList: builtPlatformList})
    }
    sort.Slice(builtModuleList, func(left int, right int) bool {
        if builtModuleList[left].Path != builtModuleList[right].Path {
            return builtModuleList[left].Path < builtModuleList[right].Path
        }

        return builtModuleList[left].Version < builtModuleList[right].Version
    })

    return builtModuleList, nil
}

/* parseListLine reads one line of listFormat: path, version, and the replacement's path and version when a replace directive answers. A replace naming another module version is the identity built; the main module, which has no version, and a replacement by a directory, this repository's own code, are not built modules */
func parseListLine(line string) (moduleVersion, bool) {
    fieldList := strings.Split(line, "\t")
    if 3 > len(fieldList) {
        return moduleVersion{}, false
    }
    if 4 <= len(fieldList) && "" != fieldList[2] {
        if "" == fieldList[3] {
            return moduleVersion{}, false
        }

        return moduleVersion{path: fieldList[2], version: fieldList[3]}, true
    }
    if "" == fieldList[1] {
        return moduleVersion{}, false
    }

    return moduleVersion{path: fieldList[0], version: fieldList[1]}, true
}

/* checkScratchModuleNotLifted refuses an alternate go.mod whose requirements go list moved: the build it listed is then not the one the module's own go.mod pins for its consumers. A requirement go list adds is the version the build already selects and is kept */
func checkScratchModuleNotLifted(scratchModPath string, requiredVersionMap map[string]string) error {
    modContent, readErr := os.ReadFile(scratchModPath)
    if nil != readErr {
        return readErr
    }
    scratchFile, parseErr := modfile.Parse(scratchModPath, modContent, nil)
    if nil != parseErr {
        return parseErr
    }

    scratchVersionMap := map[string]string{}
    for _, require := range scratchFile.Require {
        scratchVersionMap[require.Mod.Path] = require.Mod.Version
    }

    pathList := make([]string, 0, len(requiredVersionMap))
    for path := range requiredVersionMap {
        pathList = append(pathList, path)
    }
    sort.Strings(pathList)
    for _, path := range pathList {
        if requiredVersionMap[path] != scratchVersionMap[path] {
            return fmt.Errorf("%w: %s %s became %q", errScratchModuleLifted, path, requiredVersionMap[path], scratchVersionMap[path])
        }
    }

    return nil
}

/* lastLines keeps the last count lines of a command's output, on one line */
func lastLines(text string, count int) string {
    lineList := strings.Split(strings.TrimSpace(text), "\n")
    if count < len(lineList) {
        lineList = lineList[len(lineList)-count:]
    }

    return strings.Join(lineList, " | ")
}

func newDatabase(baseUrl string) *database {
    return &database{
        baseUrl:       strings.TrimSuffix(baseUrl, "/"),
        client:        &http.Client{Timeout: 60 * time.Second},
        retryDelay:    defaultRetryDelay,
        advisoryCache: map[string]*advisory{},
    }
}

/* fetch reads one document of the database and decodes it, retrying once after a short pause; a second failure is the error, so the band fails closed rather than compare against a database it could not read */
func (instance *database) fetch(path string, target any) error {
    fetchErr := instance.fetchOnce(path, target)
    if nil == fetchErr {
        return nil
    }

    time.Sleep(instance.retryDelay)

    if retryErr := instance.fetchOnce(path, target); nil != retryErr {
        return fmt.Errorf("%w (after one retry; the first attempt: %v)", retryErr, fetchErr)
    }

    return nil
}

/* fetchOnce reads one document of the database and decodes it, a status other than 200 an error */
func (instance *database) fetchOnce(path string, target any) error {
    response, getErr := instance.client.Get(instance.baseUrl + path)
    if nil != getErr {
        return getErr
    }
    defer response.Body.Close()

    if http.StatusOK != response.StatusCode {
        return fmt.Errorf("GET %s%s: %s", instance.baseUrl, path, response.Status)
    }

    body, readErr := io.ReadAll(response.Body)
    if nil != readErr {
        return readErr
    }

    return json.Unmarshal(body, target)
}

/* loadIndex reads the module index once; an empty index is an error, since every comparison against it would pass */
func (instance *database) loadIndex() error {
    var entryList []indexEntry
    if fetchErr := instance.fetch("/index/modules.json", &entryList); nil != fetchErr {
        return fetchErr
    }
    if 0 == len(entryList) {
        return errors.New("the index lists no module")
    }

    instance.indexMap = make(map[string]indexEntry, len(entryList))
    for _, entry := range entryList {
        instance.indexMap[entry.Path] = entry
    }

    return nil
}

/* advisory reads one advisory once */
func (instance *database) advisory(advisoryId string) (*advisory, error) {
    if cached, found := instance.advisoryCache[advisoryId]; true == found {
        return cached, nil
    }

    var entry advisory
    if fetchErr := instance.fetch("/ID/"+advisoryId+".json", &entry); nil != fetchErr {
        return nil, fetchErr
    }
    instance.advisoryCache[advisoryId] = &entry

    return &entry, nil
}

/* match returns every built module whose version an advisory affects: the index names the candidates, an advisory with no fixed version or one above the module's, and the advisory's own ranges decide */
func (instance *database) match(builtModuleList []builtModule) ([]hit, error) {
    hitList := []hit{}
    for _, module := range builtModuleList {
        entry, found := instance.indexMap[module.Path]
        if false == found {
            continue
        }

        candidateSet := map[string]bool{}
        for _, vulnerability := range entry.Vulns {
            if "" != vulnerability.Fixed && false == semver.IsValid("v"+vulnerability.Fixed) {
                return nil, fmt.Errorf("the index names %q as the fixed version of %s for %s, which is not a semantic version", vulnerability.Fixed, vulnerability.Id, module.Path)
            }
            if "" == vulnerability.Fixed || 0 > semver.Compare(module.Version, "v"+vulnerability.Fixed) {
                candidateSet[vulnerability.Id] = true
            }
        }

        candidateList := make([]string, 0, len(candidateSet))
        for advisoryId := range candidateSet {
            candidateList = append(candidateList, advisoryId)
        }
        sort.Strings(candidateList)

        for _, advisoryId := range candidateList {
            advisoryEntry, advisoryErr := instance.advisory(advisoryId)
            if nil != advisoryErr {
                return nil, advisoryErr
            }
            affected, fixedVersion, affectsErr := affects(advisoryEntry, module)
            if nil != affectsErr {
                return nil, affectsErr
            }
            if true == affected {
                hitList = append(hitList, hit{Path: module.Path, Version: module.Version, AdvisoryId: advisoryId, FixedVersion: fixedVersion, PlatformList: module.PlatformList})
            }
        }
    }

    return hitList, nil
}

/* affects answers whether an advisory's ranges for the module's path hold its version, and the lowest version that closes the range holding it: the events in version order, an introduced at or below the version opening the range and a fixed at or below it closing it; a withdrawn advisory affects nothing, and a version that is not a semantic version is an error rather than a guess in the sort */
func affects(entry *advisory, module builtModule) (bool, string, error) {
    if "" != entry.Withdrawn {
        return false, "", nil
    }

    for _, affected := range entry.Affected {
        if module.Path != affected.Package.Name || "Go" != affected.Package.Ecosystem {
            continue
        }
        for _, versionRange := range affected.Ranges {
            if "SEMVER" != versionRange.Type {
                continue
            }

            type event struct {
                version    string
                introduced bool
            }
            eventList := []event{}
            for _, rangeEvent := range versionRange.Events {
                for _, eventVersion := range []event{{version: rangeEvent.Introduced, introduced: true}, {version: rangeEvent.Fixed, introduced: false}} {
                    if "" == eventVersion.version {
                        continue
                    }
                    canonical := canonicalVersion(eventVersion.version)
                    if false == semver.IsValid(canonical) {
                        return false, "", fmt.Errorf("%s names %q in a range of %s, which is not a semantic version", entry.Id, eventVersion.version, module.Path)
                    }
                    eventList = append(eventList, event{version: canonical, introduced: eventVersion.introduced})
                }
            }
            sort.SliceStable(eventList, func(left int, right int) bool {
                return 0 > semver.Compare(eventList[left].version, eventList[right].version)
            })

            inside := false
            nextIndex := len(eventList)
            for eventIndex, rangeEvent := range eventList {
                if 0 < semver.Compare(rangeEvent.version, module.Version) {
                    nextIndex = eventIndex
                    break
                }
                inside = rangeEvent.introduced
            }
            if false == inside {
                continue
            }

            for _, rangeEvent := range eventList[nextIndex:] {
                if false == rangeEvent.introduced {
                    return true, rangeEvent.version, nil
                }
            }

            return true, "", nil
        }
    }

    return false, "", nil
}

/* canonicalVersion turns an OSV version, written without the v and with 0 for the first version, into a semver the comparison reads */
func canonicalVersion(version string) string {
    if "0" == version {
        return "v0.0.0-0"
    }

    return "v" + version
}

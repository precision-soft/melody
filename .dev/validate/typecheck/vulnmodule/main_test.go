package main

import (
    "archive/zip"
    "encoding/json"
    "errors"
    "io/fs"
    "net/http"
    "net/http/httptest"
    "os"
    "os/exec"
    "path/filepath"
    "strings"
    "sync"
    "testing"
)

const (
    vulnerableModulePath = "example.com/vulnerable"
    localModulePath      = "example.com/local"
    fixtureAdvisoryId    = "GO-0000-0001"
)

/* fixtureEnvironment is what every go command of a pin runs under: a file proxy serving the vulnerable module at v1.0.0, inside the advisory's range, and v1.1.0, the fix, a module cache of the test's own, and no checksum database */
type fixtureEnvironment struct {
    environmentList []string
    rootDirectory   string
}

/* newFixtureEnvironment writes the proxy and answers the environment the go commands read it through */
func newFixtureEnvironment(t *testing.T) fixtureEnvironment {
    t.Helper()

    rootDirectory := t.TempDir()
    proxyDirectory := filepath.Join(rootDirectory, "proxy")
    moduleCacheDirectory := filepath.Join(rootDirectory, "modcache")

    versionDirectory := filepath.Join(proxyDirectory, vulnerableModulePath, "@v")
    if mkdirErr := os.MkdirAll(versionDirectory, 0o755); nil != mkdirErr {
        t.Fatal(mkdirErr)
    }

    modContent := "module " + vulnerableModulePath + "\n\ngo 1.22\n"
    sourceContent := "package vulnerable\n\nfunc Use() string {\n    return \"vulnerable\"\n}\n"
    for _, version := range []string{"v1.0.0", "v1.1.0"} {
        writeFile(t, filepath.Join(versionDirectory, version+".mod"), modContent)
        writeFile(t, filepath.Join(versionDirectory, version+".info"), `{"Version":"`+version+`","Time":"2026-01-01T00:00:00Z"}`)

        zipFile, createErr := os.Create(filepath.Join(versionDirectory, version+".zip"))
        if nil != createErr {
            t.Fatal(createErr)
        }
        zipWriter := zip.NewWriter(zipFile)
        prefix := vulnerableModulePath + "@" + version + "/"
        for name, content := range map[string]string{"go.mod": modContent, "vulnerable.go": sourceContent} {
            entryWriter, entryErr := zipWriter.Create(prefix + name)
            if nil != entryErr {
                t.Fatal(entryErr)
            }
            if _, writeErr := entryWriter.Write([]byte(content)); nil != writeErr {
                t.Fatal(writeErr)
            }
        }
        if closeErr := zipWriter.Close(); nil != closeErr {
            t.Fatal(closeErr)
        }
        if closeErr := zipFile.Close(); nil != closeErr {
            t.Fatal(closeErr)
        }
    }
    writeFile(t, filepath.Join(versionDirectory, "list"), "v1.0.0\nv1.1.0\n")

    /* the module cache is written read-only, which the temporary directory's removal cannot delete */
    t.Cleanup(func() {
        _ = filepath.WalkDir(moduleCacheDirectory, func(path string, entry fs.DirEntry, walkErr error) error {
            if nil == walkErr {
                _ = os.Chmod(path, 0o755)
            }

            return nil
        })
    })

    return fixtureEnvironment{
        rootDirectory: rootDirectory,
        environmentList: []string{
            "GOPROXY=file://" + filepath.ToSlash(proxyDirectory),
            "GOSUMDB=off",
            "GONOSUMDB=",
            "GOPRIVATE=",
            "GOMODCACHE=" + moduleCacheDirectory,
            "GOTOOLCHAIN=local",
        },
    }
}

/* newFixtureDatabase serves the index and the advisory of the vulnerable module: affected from the first version, fixed in v1.1.0 */
func newFixtureDatabase(t *testing.T) *database {
    t.Helper()

    indexContent := `[{"path":"` + vulnerableModulePath + `","vulns":[{"id":"` + fixtureAdvisoryId + `","modified":"2026-01-01T00:00:00Z","fixed":"1.1.0"}]}]`
    advisoryContent := `{"id":"` + fixtureAdvisoryId + `","affected":[{"package":{"name":"` + vulnerableModulePath + `","ecosystem":"Go"},"ranges":[{"type":"SEMVER","events":[{"introduced":"0"},{"fixed":"1.1.0"}]}]}]}`

    server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        switch request.URL.Path {
        case "/index/modules.json":
            _, _ = writer.Write([]byte(indexContent))
        case "/ID/" + fixtureAdvisoryId + ".json":
            _, _ = writer.Write([]byte(advisoryContent))
        default:
            http.NotFound(writer, request)
        }
    }))
    t.Cleanup(server.Close)

    vulnerabilityDatabase := newDatabase(server.URL)
    if loadErr := vulnerabilityDatabase.loadIndex(); nil != loadErr {
        t.Fatal(loadErr)
    }

    return vulnerabilityDatabase
}

func writeFile(t *testing.T, path string, content string) {
    t.Helper()

    if mkdirErr := os.MkdirAll(filepath.Dir(path), 0o755); nil != mkdirErr {
        t.Fatal(mkdirErr)
    }
    if writeErr := os.WriteFile(path, []byte(content), 0o644); nil != writeErr {
        t.Fatal(writeErr)
    }
}

/* writeModule writes one fixture module: its go.mod requiring the vulnerable module at the version given, a source file and a test file, each importing the vulnerable module only when asked */
func writeModule(t *testing.T, directory string, modulePath string, requireLineList []string, sourceImports bool, testImports bool) {
    t.Helper()

    modContent := "module " + modulePath + "\n\ngo 1.22\n"
    if 0 < len(requireLineList) {
        modContent = modContent + "\nrequire (\n\t" + strings.Join(requireLineList, "\n\t") + "\n)\n"
    }
    writeFile(t, filepath.Join(directory, "go.mod"), modContent)

    packageName := filepath.Base(directory)
    sourceContent := "package " + packageName + "\n\nfunc Name() string {\n    return \"" + packageName + "\"\n}\n"
    if true == sourceImports {
        sourceContent = "package " + packageName + "\n\nimport \"" + vulnerableModulePath + "\"\n\nfunc Name() string {\n    return vulnerable.Use()\n}\n"
    }
    writeFile(t, filepath.Join(directory, packageName+".go"), sourceContent)

    testContent := "package " + packageName + "\n\nimport \"testing\"\n\nfunc TestName(t *testing.T) {\n    _ = Name()\n}\n"
    if true == testImports {
        testContent = "package " + packageName + "\n\nimport (\n    \"testing\"\n\n    \"" + vulnerableModulePath + "\"\n)\n\nfunc TestName(t *testing.T) {\n    _ = vulnerable.Use()\n}\n"
    }
    writeFile(t, filepath.Join(directory, packageName+"_test.go"), testContent)
}

/* scan runs the band's two steps over one fixture module: the built modules, then their comparison with the database */
func scan(t *testing.T, environment fixtureEnvironment, vulnerabilityDatabase *database, moduleDirectory string, localReplaceMap map[string]string) []hit {
    t.Helper()

    builtModuleList, listErr := listBuiltModules(moduleDirectory, filepath.Join(environment.rootDirectory, "scratch"), localReplaceMap, environment.environmentList)
    if nil != listErr {
        t.Fatal(listErr)
    }

    hitList, matchErr := vulnerabilityDatabase.match(builtModuleList)
    if nil != matchErr {
        t.Fatal(matchErr)
    }

    return hitList
}

func assertOneHit(t *testing.T, hitList []hit, version string) {
    t.Helper()

    if 1 != len(hitList) {
        t.Fatalf("want one hit on %s@%s, got %+v", vulnerableModulePath, version, hitList)
    }
    if vulnerableModulePath != hitList[0].Path || version != hitList[0].Version || fixtureAdvisoryId != hitList[0].AdvisoryId || "v1.1.0" != hitList[0].FixedVersion {
        t.Fatalf("want %s@%s %s fixed in v1.1.0, got %+v", vulnerableModulePath, version, fixtureAdvisoryId, hitList[0])
    }
}

/* a vulnerable version reached only from a _test.go is a hit: the band lists the build of the tests too, which govulncheck does not follow */
func TestVersionReachedOnlyFromATestFileIsAHit(t *testing.T) {
    environment := newFixtureEnvironment(t)
    vulnerabilityDatabase := newFixtureDatabase(t)

    moduleDirectory := filepath.Join(environment.rootDirectory, "testonly")
    writeModule(t, moduleDirectory, "example.com/testonly", []string{vulnerableModulePath + " v1.0.0"}, false, true)

    assertOneHit(t, scan(t, environment, vulnerabilityDatabase, moduleDirectory, map[string]string{}), "v1.0.0")
}

/* a vulnerable version a module pins is a hit even when its workspace lifts it to the fix: the band reads the module with the workspace off, as a consumer does */
func TestVersionLiftedByTheWorkspaceIsAHit(t *testing.T) {
    /* the go command finds the fixture's go.work on its own unless the band turns the workspace off itself */
    t.Setenv("GOWORK", "")

    environment := newFixtureEnvironment(t)
    vulnerabilityDatabase := newFixtureDatabase(t)

    workspaceDirectory := filepath.Join(environment.rootDirectory, "workspace")
    moduleDirectory := filepath.Join(workspaceDirectory, "lifted")
    writeModule(t, moduleDirectory, "example.com/lifted", []string{vulnerableModulePath + " v1.0.0"}, true, false)
    writeModule(t, filepath.Join(workspaceDirectory, "lifter"), "example.com/lifter", []string{vulnerableModulePath + " v1.1.0"}, true, false)
    writeFile(t, filepath.Join(workspaceDirectory, "go.work"), "go 1.22\n\nuse (\n\t./lifted\n\t./lifter\n)\n")

    /* the blind spot itself: through the workspace the module builds the fixed version; each module is tidied first, so the workspace reads complete checksums */
    for _, workspaceModuleName := range []string{"lifted", "lifter"} {
        tidyCommand := exec.Command("go", "mod", "tidy")
        tidyCommand.Dir = filepath.Join(workspaceDirectory, workspaceModuleName)
        tidyCommand.Env = append(append(os.Environ(), "GOWORK=off", "GOFLAGS="), environment.environmentList...)
        if tidyOutput, tidyErr := tidyCommand.CombinedOutput(); nil != tidyErr {
            t.Fatalf("go mod tidy in %s: %v: %s", workspaceModuleName, tidyErr, tidyOutput)
        }
    }
    command := exec.Command("go", "list", "-m", vulnerableModulePath)
    command.Dir = moduleDirectory
    command.Env = append(append(os.Environ(), "GOWORK=", "GOFLAGS="), environment.environmentList...)
    output, runErr := command.CombinedOutput()
    if nil != runErr {
        t.Fatalf("go list -m through the workspace: %v: %s", runErr, output)
    }
    if vulnerableModulePath+" v1.1.0" != strings.TrimSpace(string(output)) {
        t.Fatalf("want the workspace to lift the module to v1.1.0, got %q", output)
    }

    assertOneHit(t, scan(t, environment, vulnerabilityDatabase, moduleDirectory, map[string]string{}), "v1.0.0")
}

/* a local module no tag releases is replaced by its directory, so a vulnerable version it pins counts for the module requiring it */
func TestVersionPinnedByAnUnreleasedLocalModuleIsAHit(t *testing.T) {
    environment := newFixtureEnvironment(t)
    vulnerabilityDatabase := newFixtureDatabase(t)

    localDirectory := filepath.Join(environment.rootDirectory, "local")
    writeModule(t, localDirectory, localModulePath, []string{vulnerableModulePath + " v1.0.0"}, true, false)

    moduleDirectory := filepath.Join(environment.rootDirectory, "consumer")
    writeModule(t, moduleDirectory, "example.com/consumer", []string{localModulePath + " v0.0.0"}, false, false)
    writeFile(t, filepath.Join(moduleDirectory, "consumer.go"), "package consumer\n\nimport \""+localModulePath+"\"\n\nfunc Name() string {\n    return local.Name()\n}\n")

    assertOneHit(t, scan(t, environment, vulnerabilityDatabase, moduleDirectory, map[string]string{localModulePath: localDirectory}), "v1.0.0")

    if _, statErr := os.Stat(filepath.Join(moduleDirectory, "go.sum")); false == os.IsNotExist(statErr) {
        t.Fatalf("the module's own tree was written: go.sum %v", statErr)
    }
}

/* a module building the fixed version, from its code and its tests alike, is quiet */
func TestCleanModuleIsQuiet(t *testing.T) {
    environment := newFixtureEnvironment(t)
    vulnerabilityDatabase := newFixtureDatabase(t)

    moduleDirectory := filepath.Join(environment.rootDirectory, "clean")
    writeModule(t, moduleDirectory, "example.com/clean", []string{vulnerableModulePath + " v1.1.0"}, true, true)

    if hitList := scan(t, environment, vulnerabilityDatabase, moduleDirectory, map[string]string{}); 0 != len(hitList) {
        t.Fatalf("want no hit on a module building the fix, got %+v", hitList)
    }
}

/* the ranges are read in version order: a version before a later introduction, at a fix, between two ranges or past the last fix is outside, and a withdrawn advisory affects nothing */
func TestAffectsReadsTheRanges(t *testing.T) {
    var entry advisory
    entryContent := `{"id":"GO-0000-0002","affected":[{"package":{"name":"example.com/ranged","ecosystem":"Go"},"ranges":[{"type":"SEMVER","events":[{"introduced":"1.2.0"},{"fixed":"1.3.0"},{"introduced":"2.0.0"},{"fixed":"2.0.5-0.20260101000000-abcdefabcdef"}]}]}]}`
    if unmarshalErr := json.Unmarshal([]byte(entryContent), &entry); nil != unmarshalErr {
        t.Fatal(unmarshalErr)
    }

    caseMap := map[string]string{
        "v1.1.9":  "",
        "v1.2.0":  "v1.3.0",
        "v1.2.9":  "v1.3.0",
        "v1.3.0":  "",
        "v1.9.0":  "",
        "v2.0.0":  "v2.0.5-0.20260101000000-abcdefabcdef",
        "v2.0.4":  "v2.0.5-0.20260101000000-abcdefabcdef",
        "v2.0.5":  "",
        "v3.0.0":  "",

        /* a pseudo-version sorts by its base and its timestamp */
        "v1.2.1-0.20250101000000-aaaaaaaaaaaa": "v1.3.0",
        "v1.3.1-0.20250101000000-aaaaaaaaaaaa": "",
        "v2.0.5-0.20250101000000-aaaaaaaaaaaa": "v2.0.5-0.20260101000000-abcdefabcdef",
        "v2.0.5-0.20270101000000-aaaaaaaaaaaa": "",

        /* +incompatible is build metadata, which the comparison ignores */
        "v2.0.4+incompatible": "v2.0.5-0.20260101000000-abcdefabcdef",
        "v3.0.0+incompatible": "",
    }
    for version, wantFixed := range caseMap {
        affected, fixedVersion, affectsErr := affects(&entry, builtModule{Path: "example.com/ranged", Version: version})
        if nil != affectsErr {
            t.Fatalf("%s: %v", version, affectsErr)
        }
        if ("" != wantFixed) != affected || wantFixed != fixedVersion {
            t.Errorf("%s: want affected %v fixed %q, got %v %q", version, "" != wantFixed, wantFixed, affected, fixedVersion)
        }
    }

    if affected, _, _ := affects(&entry, builtModule{Path: "example.com/other", Version: "v1.2.0"}); true == affected {
        t.Error("a range of another module affected the version")
    }

    entry.Withdrawn = "2026-01-02T00:00:00Z"
    if affected, _, _ := affects(&entry, builtModule{Path: "example.com/ranged", Version: "v1.2.0"}); true == affected {
        t.Error("a withdrawn advisory affected the version")
    }
}

/* a range with an introduced and no fixed holds every version from the introduction on, and names no fix */
func TestAffectsReadsAnIntroducedOnlyRange(t *testing.T) {
    var entry advisory
    entryContent := `{"id":"GO-0000-0003","affected":[{"package":{"name":"example.com/open","ecosystem":"Go"},"ranges":[{"type":"SEMVER","events":[{"introduced":"1.2.0"}]}]}]}`
    if unmarshalErr := json.Unmarshal([]byte(entryContent), &entry); nil != unmarshalErr {
        t.Fatal(unmarshalErr)
    }

    for version, wantAffected := range map[string]bool{"v1.1.9": false, "v1.2.0": true, "v9.0.0": true} {
        affected, fixedVersion, affectsErr := affects(&entry, builtModule{Path: "example.com/open", Version: version})
        if nil != affectsErr {
            t.Fatalf("%s: %v", version, affectsErr)
        }
        if wantAffected != affected || "" != fixedVersion {
            t.Errorf("%s: want affected %v and no fix, got %v %q", version, wantAffected, affected, fixedVersion)
        }
    }
}

/* a version of an advisory that is not a semantic version is an error, never a silent place in the sort */
func TestAffectsRefusesAVersionThatIsNotSemantic(t *testing.T) {
    var entry advisory
    entryContent := `{"id":"GO-0000-0004","affected":[{"package":{"name":"example.com/broken","ecosystem":"Go"},"ranges":[{"type":"SEMVER","events":[{"introduced":"0"},{"fixed":"1.x"}]}]}]}`
    if unmarshalErr := json.Unmarshal([]byte(entryContent), &entry); nil != unmarshalErr {
        t.Fatal(unmarshalErr)
    }

    if _, _, affectsErr := affects(&entry, builtModule{Path: "example.com/broken", Version: "v1.0.0"}); nil == affectsErr || false == strings.Contains(affectsErr.Error(), `"1.x"`) {
        t.Fatalf("want an error naming the version 1.x, got %v", affectsErr)
    }
}

/* a module the index lists with no fixed version is a candidate at every version, and its hit names no fix */
func TestIndexEntryWithNoFixedVersionIsACandidate(t *testing.T) {
    indexContent := `[{"path":"example.com/unfixed","vulns":[{"id":"GO-0000-0005","modified":"2026-01-01T00:00:00Z"}]}]`
    advisoryContent := `{"id":"GO-0000-0005","affected":[{"package":{"name":"example.com/unfixed","ecosystem":"Go"},"ranges":[{"type":"SEMVER","events":[{"introduced":"0"}]}]}]}`
    vulnerabilityDatabase := newServedDatabase(t, map[string]string{"/index/modules.json": indexContent, "/ID/GO-0000-0005.json": advisoryContent}, 0)

    hitList, matchErr := vulnerabilityDatabase.match([]builtModule{{Path: "example.com/unfixed", Version: "v9.9.9"}})
    if nil != matchErr {
        t.Fatal(matchErr)
    }
    if 1 != len(hitList) || "GO-0000-0005" != hitList[0].AdvisoryId || "" != hitList[0].FixedVersion {
        t.Fatalf("want one hit with no fix, got %+v", hitList)
    }
}

/* a database read is retried once: one failure is absorbed, two fail the run, for the index and for an advisory alike */
func TestDatabaseReadRetriesOnceThenFails(t *testing.T) {
    indexContent := `[{"path":"` + vulnerableModulePath + `","vulns":[{"id":"` + fixtureAdvisoryId + `","fixed":"1.1.0"}]}]`
    advisoryContent := `{"id":"` + fixtureAdvisoryId + `","affected":[{"package":{"name":"` + vulnerableModulePath + `","ecosystem":"Go"},"ranges":[{"type":"SEMVER","events":[{"introduced":"0"},{"fixed":"1.1.0"}]}]}]}`
    documentMap := map[string]string{"/index/modules.json": indexContent, "/ID/" + fixtureAdvisoryId + ".json": advisoryContent}

    retried := newServedDatabase(t, documentMap, 1)
    hitList, matchErr := retried.match([]builtModule{{Path: vulnerableModulePath, Version: "v1.0.0"}})
    if nil != matchErr || 1 != len(hitList) {
        t.Fatalf("want one failure per document absorbed by the retry, got %+v %v", hitList, matchErr)
    }

    failingIndex := newDatabase(newFailingServer(t, documentMap, 2, "/index/modules.json"))
    failingIndex.retryDelay = 0
    if loadErr := failingIndex.loadIndex(); nil == loadErr || false == strings.Contains(loadErr.Error(), "after one retry") {
        t.Fatalf("want the index read to fail after one retry, got %v", loadErr)
    }

    failingAdvisory := newDatabase(newFailingServer(t, documentMap, 2, "/ID/"+fixtureAdvisoryId+".json"))
    failingAdvisory.retryDelay = 0
    if loadErr := failingAdvisory.loadIndex(); nil != loadErr {
        t.Fatal(loadErr)
    }
    if _, matchErr := failingAdvisory.match([]builtModule{{Path: vulnerableModulePath, Version: "v1.0.0"}}); nil == matchErr || false == strings.Contains(matchErr.Error(), "after one retry") {
        t.Fatalf("want the advisory read to fail after one retry, got %v", matchErr)
    }
}

/* newServedDatabase serves the documents given, each failing with a 503 the first failureCount times it is asked for, and answers the database with its index loaded */
func newServedDatabase(t *testing.T, documentMap map[string]string, failureCount int) *database {
    t.Helper()

    vulnerabilityDatabase := newDatabase(newFailingServer(t, documentMap, failureCount, ""))
    vulnerabilityDatabase.retryDelay = 0
    if loadErr := vulnerabilityDatabase.loadIndex(); nil != loadErr {
        t.Fatal(loadErr)
    }

    return vulnerabilityDatabase
}

/* newFailingServer serves the documents given; the one named by failingPath, or every one when it is empty, fails with a 503 the first failureCount times */
func newFailingServer(t *testing.T, documentMap map[string]string, failureCount int, failingPath string) string {
    t.Helper()

    var lock sync.Mutex
    failureCountMap := map[string]int{}
    server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        lock.Lock()
        defer lock.Unlock()

        if "" == failingPath || failingPath == request.URL.Path {
            if failureCountMap[request.URL.Path] < failureCount {
                failureCountMap[request.URL.Path]++
                http.Error(writer, "unavailable", http.StatusServiceUnavailable)

                return
            }
        }
        content, found := documentMap[request.URL.Path]
        if false == found {
            http.NotFound(writer, request)

            return
        }
        _, _ = writer.Write([]byte(content))
    }))
    t.Cleanup(server.Close)

    return server.URL
}

/* a replace naming another module version is compared under the replacement: a fixed requirement replaced by the vulnerable version is a hit, and a vulnerable requirement replaced by the fix is quiet */
func TestReplaceByAnotherModuleVersionIsComparedUnderTheReplacement(t *testing.T) {
    environment := newFixtureEnvironment(t)
    vulnerabilityDatabase := newFixtureDatabase(t)

    downgradedDirectory := filepath.Join(environment.rootDirectory, "downgraded")
    writeModule(t, downgradedDirectory, "example.com/downgraded", []string{vulnerableModulePath + " v1.1.0"}, true, false)
    appendFile(t, filepath.Join(downgradedDirectory, "go.mod"), "\nreplace "+vulnerableModulePath+" => "+vulnerableModulePath+" v1.0.0\n")
    assertOneHit(t, scan(t, environment, vulnerabilityDatabase, downgradedDirectory, map[string]string{}), "v1.0.0")

    upgradedDirectory := filepath.Join(environment.rootDirectory, "upgraded")
    writeModule(t, upgradedDirectory, "example.com/upgraded", []string{vulnerableModulePath + " v1.0.0"}, true, false)
    appendFile(t, filepath.Join(upgradedDirectory, "go.mod"), "\nreplace "+vulnerableModulePath+" => "+vulnerableModulePath+" v1.1.0\n")
    if hitList := scan(t, environment, vulnerabilityDatabase, upgradedDirectory, map[string]string{}); 0 != len(hitList) {
        t.Fatalf("want no hit on a vulnerable requirement replaced by the fix, got %+v", hitList)
    }
}

/* a vulnerable version only one platform's build takes is a hit, naming the platforms that take it */
func TestVersionReachedOnlyOnOnePlatformIsAHitNamingIt(t *testing.T) {
    environment := newFixtureEnvironment(t)
    vulnerabilityDatabase := newFixtureDatabase(t)

    moduleDirectory := filepath.Join(environment.rootDirectory, "windowsonly")
    writeModule(t, moduleDirectory, "example.com/windowsonly", []string{vulnerableModulePath + " v1.0.0"}, false, false)
    writeFile(t, filepath.Join(moduleDirectory, "windowsonly_windows.go"), "//go:build windows\n\npackage windowsonly\n\nimport \""+vulnerableModulePath+"\"\n\nfunc Windows() string {\n    return vulnerable.Use()\n}\n")

    hitList := scan(t, environment, vulnerabilityDatabase, moduleDirectory, map[string]string{})
    assertOneHit(t, hitList, "v1.0.0")
    if "windows/amd64" != strings.Join(hitList[0].PlatformList, ",") {
        t.Fatalf("want the hit to name windows/amd64, got %v", hitList[0].PlatformList)
    }
}

/* a go list that moves a requirement of the alternate go.mod is refused by name; one that only adds a requirement is not */
func TestScratchModuleLiftIsRefused(t *testing.T) {
    scratchModPath := filepath.Join(t.TempDir(), "scratch.mod")
    requiredVersionMap := map[string]string{vulnerableModulePath: "v1.0.0"}

    writeFile(t, scratchModPath, "module example.com/scratch\n\ngo 1.22\n\nrequire (\n\t"+vulnerableModulePath+" v1.0.0\n\texample.com/added v1.0.0\n)\n")
    if checkErr := checkScratchModuleNotLifted(scratchModPath, requiredVersionMap); nil != checkErr {
        t.Fatalf("want an added requirement accepted, got %v", checkErr)
    }

    writeFile(t, scratchModPath, "module example.com/scratch\n\ngo 1.22\n\nrequire "+vulnerableModulePath+" v1.1.0\n")
    if checkErr := checkScratchModuleNotLifted(scratchModPath, requiredVersionMap); false == errors.Is(checkErr, errScratchModuleLifted) {
        t.Fatalf("want errScratchModuleLifted, got %v", checkErr)
    }
}

/* the list line names the replacement when a replace answers, skips a directory replacement and the main module */
func TestParseListLine(t *testing.T) {
    caseMap := map[string]moduleVersion{
        "example.com/a\tv1.0.0\t":                          {path: "example.com/a", version: "v1.0.0"},
        "example.com/a\tv1.0.0\texample.com/b\tv1.2.0":     {path: "example.com/b", version: "v1.2.0"},
        "example.com/a\tv1.0.0\t../local\t":               {},
        "example.com/main\t\t":                              {},
        "":                                                   {},
    }
    for line, want := range caseMap {
        module, built := parseListLine(line)
        if (moduleVersion{} != want) != built || want != module {
            t.Errorf("%q: want %+v, got %+v %v", line, want, module, built)
        }
    }
}

func appendFile(t *testing.T, path string, content string) {
    t.Helper()

    existingContent, readErr := os.ReadFile(path)
    if nil != readErr {
        t.Fatal(readErr)
    }
    writeFile(t, path, string(existingContent)+content)
}

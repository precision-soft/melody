package main

import (
    "fmt"
    "os"
    "path/filepath"
    "strings"
    "testing"
)

/* writeFixtureRepository writes a repository root with a v4 module holding one declaration per reading the band has to make, so each assertion below names what it is about. */
func writeFixtureRepository(t *testing.T) string {
    t.Helper()

    rootDirectory := t.TempDir()
    fileMap := map[string]string{
        "v4/go.mod": "module github.com/precision-soft/melody/v4\n\ngo 1.25\n",
        "v4/bound/bound.go": `package bound

type Unit interface{ ~int | ~int64 }

type Limit[T Unit] struct{ value T }

type Count = Limit[int]

type Rule[T Unit] struct {
    Name              string
    Default           T
    DefaultUnlimited  bool
    Minimum           T
    Maximum           T
    UnlimitedAdmitted bool
}

type BackoffRule struct {
    Name           string
    InitialDefault int
}
`,
        "v4/config/contract/contract.go": `package contract

type EnvironmentKey struct {
    Key string
}
`,
        "v4/config/config.go": `package config

const SampleSizeKey = "MELODY_SAMPLE_SIZE"

const EnvironmentDevelopment = "dev"

const notAnEnvironmentName = "MELODY_NOT"
`,
        "v4/internal/warning.go": `package internal

const BootWarningNameSample = "sample.warning"
`,
        "v4/sample/sample.go": `package sample

import (
    "crypto/tls"
    "fmt"
    "os"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/config"
    configcontract "github.com/precision-soft/melody/v4/config/contract"
)

type SampleMode string

type SampleLabel string

const SampleModeOpen SampleMode = "open"

type SampleOrder int

const (
    SampleOrderAscending SampleOrder = iota
    SampleOrderDescending
)

type SampleConfig struct {
    Size            bound.Count
    Disabled        bool
    Name            string
    Trusted         bool
    Verbose         bool
    Mode            SampleMode
    HeadersDisabled []string
    Label           SampleLabel
    Wait            time.Duration
    Order           SampleOrder
    Decide          func(string) bool
    Hosts           []string
    Transport       *tls.Config
    Namer           fmt.Stringer
    Count           int
}

type SampleSpecification struct {
    Strict bool
}

type Kernel struct{}

func (instance Kernel) DebugMode() bool {
    return false
}

func Profiles(kernel Kernel) bool {
    return kernel.DebugMode()
}

func SizeOf() int {
    return 8
}

type SampleResult struct {
    Disabled bool
}

const sampleFileMode os.FileMode = 0o640

var sizeRule = bound.Rule[int]{Name: "SampleConfig.Size", Default: 8, Minimum: 1}

var widthRule = bound.Rule[int]{Name: "SampleConfig.Width", Default: 8, Minimum: 1, Maximum: 64}

var openRule = bound.Rule[int]{Name: "SampleConfig.Open", Default: 8, UnlimitedAdmitted: true}

var endlessRule = bound.Rule[int]{Name: "SampleConfig.Endless", Default: 8, DefaultUnlimited: true}

var backoffRule = bound.BackoffRule{Name: "SampleConfig.Backoff", InitialDefault: 1}

var moduleKey = configcontract.EnvironmentKey{Key: "MELODY_MODULE_KEY"}

func Configure(size int) {}

func namedRule(name string) bound.Rule[int] {
    return bound.Rule[int]{Name: name, Default: 1}
}

func Write(path string) error {
    return os.MkdirAll(path, 0o750)
}

func Read(path string, mode os.FileMode) error {
    return os.MkdirAll(path, mode)
}

func writeThrough(path string, mode os.FileMode) error {
    return os.WriteFile(path, nil, mode)
}

func WriteHelper(path string) error {
    if nil != writeThrough(path, sampleFileMode) {
        return nil
    }

    return writeThrough(path, 0o644)
}

func modeOf() os.FileMode {
    return 0o600
}

func maskOf() (os.FileMode, error) {
    if nil != writeThrough("", 0o2) {
        return 0, nil
    }

    return modeOf(), nil
}

func Opens(environment string) bool {
    return config.EnvironmentDevelopment == environment
}

func Selects(environment string) int {
    switch environment {
    case config.EnvironmentDevelopment:
        return 1
    }

    return 0
}

type registrar struct{}

func (instance registrar) DeclareBootWarning(name string, config int) {}

func Register(instance registrar) {
    instance.DeclareBootWarning("sample.moduleWarning", 0)
}
`,
    }

    for relativePath, content := range fileMap {
        absolutePath := filepath.Join(rootDirectory, relativePath)
        if makeErr := os.MkdirAll(filepath.Dir(absolutePath), 0o755); nil != makeErr {
            t.Fatalf("create %s: %v", relativePath, makeErr)
        }
        if writeErr := os.WriteFile(absolutePath, []byte(content), 0o644); nil != writeErr {
            t.Fatalf("write %s: %v", relativePath, writeErr)
        }
    }

    return rootDirectory
}

const tableHead = "| key | kind | protects against | default | door | reason | documented |\n|---|---|---|---|---|---|---|\n"

/* cleanRowList is a document every check of the fixture passes */
var cleanRowList = []string{
    "| `v4/sample.SampleConfig.Size` | limit | memory | 8 | `value:v4/sample.SampleConfig.Size` | class T | — |",
    "| `v4/sample.SampleConfig.Width` | limit | memory | 8 | `value:v4/sample.SampleConfig.Size` | a terminal is never wider | — |",
    "| `v4/sample.SampleConfig.Open` | limit | memory | 8 | `off:v4/sample.SampleConfig.Size` | — | — |",
    "| `v4/sample.SampleConfig.Endless` | limit | memory | unlimited | `off:v4/sample.SampleConfig.Size` | — | — |",
    "| `v4/sample.SampleConfig.Backoff` | limit | a retry storm | 1 | `value:v4/sample.Configure` | class T | — |",
    "| `v4/sample.namedRule#1` | limit | memory | 1 | `value:v4/sample.Configure`, `env:MELODY_SAMPLE_SIZE` | class T | — |",
    "| `v4/sample.Write#1` | mode | a world-readable directory | 0750 | none | the owner's | — |",
    "| `v4/sample.sampleFileMode` | mode | a world-readable file | 0640 | `env:MELODY_MODULE_KEY` | — | — |",
    "| `v4/sample.WriteHelper#1` | mode | a world-readable file | 0644 | none | handed to a helper | — |",
    "| `v4/sample.modeOf#1` | mode | a world-readable file | 0600 | none | returned | — |",
    "| `v4/config.EnvironmentDevelopment` | switch | a development aid left open | shut | `env:MELODY_SAMPLE_SIZE` | opens v4/sample.Opens, v4/sample.Selects and v4/sample.Profiles | — |",
    "| `sample.warning` | warning | a silent misconfiguration | written | `env:MELODY_SAMPLE_SIZE` | — | — |",
    "| `sample.moduleWarning` | warning | a silent misconfiguration | written | none | written always | — |",
    "| `v4/sample.SampleConfig.Disabled` | protection | the sample | on | `off:v4/sample.SampleConfig.Disabled` | — | — |",
    "| `v4/sample.SampleConfig.Trusted` | protection | a forged header | not trusted | `off:v4/sample.SampleConfig.Trusted`, `value:v4/sample.SampleConfig.Mode`, `off:v4/sample.SampleConfig.HeadersDisabled` | — | — |",
}

/* cleanNotDoorList writes off the one candidate field that turns nothing off */
var cleanNotDoorList = []string{
    "v4/sample.SampleConfig.Verbose ~ prints more, loosens nothing",
    "v4/sample.SampleConfig.Name ~ a name",
    "v4/sample.SampleConfig.Label ~ a label",
    "v4/sample.SampleConfig.Order ~ the order of a listing, SampleOrderAscending or SampleOrderDescending",
    "v4/sample.SampleConfig.Decide ~ the application's own code",
    "v4/sample.SampleConfig.Hosts ~ addresses the deployment owns",
    "v4/sample.SampleConfig.Transport ~ the dial's own configuration",
    "v4/sample.SampleConfig.Namer ~ a collaborator",
    "v4/sample.SampleSpecification.Strict ~ refuses more, loosens nothing",
}

func runCheck(t *testing.T, rootDirectory string, rowList []string) []failure {
    t.Helper()

    return runCheckWithNotDoors(t, rootDirectory, rowList, cleanNotDoorList)
}

func runCheckWithNotDoors(t *testing.T, rootDirectory string, rowList []string, notDoorTextList []string) []failure {
    t.Helper()

    notDoorPath := filepath.Join(rootDirectory, "defaults.not-doors")
    if writeErr := os.WriteFile(notDoorPath, []byte("# head\n"+strings.Join(notDoorTextList, "\n")+"\n"), 0o644); nil != writeErr {
        t.Fatalf("write the not-doors file: %v", writeErr)
    }
    notDoorList, notDoorErr := readNotDoors(notDoorPath)
    if nil != notDoorErr {
        t.Fatalf("read the not-doors file: %v", notDoorErr)
    }

    documentPath := filepath.Join(rootDirectory, "DEFAULTS.md")
    if writeErr := os.WriteFile(documentPath, []byte("# Defaults\n\n"+tableHead+strings.Join(rowList, "\n")+"\n"), 0o644); nil != writeErr {
        t.Fatalf("write the document: %v", writeErr)
    }

    measured, measureErr := measure(rootDirectory, []string{"v4"}, append(os.Environ(), "GOWORK=off", "GOFLAGS=-mod=mod"))
    if nil != measureErr {
        t.Fatalf("measure: %v", measureErr)
    }

    rowListRead, parseFailureList, readErr := readDocument(documentPath)
    if nil != readErr {
        t.Fatalf("read: %v", readErr)
    }

    return append(parseFailureList, check(measured, rowListRead, notDoorList)...)
}

func replaceRow(rowList []string, prefix string, replacement string) []string {
    result := []string{}
    for _, current := range rowList {
        if true == strings.HasPrefix(current, prefix) {
            if "" != replacement {
                result = append(result, replacement)
            }

            continue
        }
        result = append(result, current)
    }

    return result
}

func expectFailure(t *testing.T, failureList []failure, kind string, key string, fragment string) {
    t.Helper()

    for _, current := range failureList {
        if kind == current.kind && key == current.key && true == strings.Contains(current.message, fragment) {
            return
        }
    }

    t.Fatalf("expected the failure %s ~ %s ~ …%s…, got %+v", kind, key, fragment, failureList)
}

func TestCheck_ACleanDocumentPasses(t *testing.T) {
    failureList := runCheck(t, writeFixtureRepository(t), cleanRowList)
    if 0 != len(failureList) {
        t.Fatalf("expected no failure, got %+v", failureList)
    }
}

func TestCheck_ARuleWithoutARowFails(t *testing.T) {
    rowList := replaceRow(cleanRowList, "| `v4/sample.SampleConfig.Backoff`", "")
    expectFailure(t, runCheck(t, writeFixtureRepository(t), rowList), kindLimit, "v4/sample.SampleConfig.Backoff", "has no row")
}

func TestCheck_ADeadRowFails(t *testing.T) {
    rowList := append(append([]string{}, cleanRowList...), "| `v4/sample.SampleConfig.Gone` | limit | memory | 8 | `value:v4/sample.SampleConfig.Size` | class T | — |")
    expectFailure(t, runCheck(t, writeFixtureRepository(t), rowList), kindLimit, "v4/sample.SampleConfig.Gone", "declares no such")
}

func TestCheck_ANoneDoorWithoutAReasonFails(t *testing.T) {
    rowList := replaceRow(cleanRowList, "| `v4/sample.Write#1`", "| `v4/sample.Write#1` | mode | a world-readable directory | 0750 | none | — | — |")
    expectFailure(t, runCheck(t, writeFixtureRepository(t), rowList), kindRow, "v4/sample.Write#1", "door is none and the reason is empty")
}

func TestCheck_AnEnvironmentDoorOnAProtectionFailsUnlessItHardens(t *testing.T) {
    rootDirectory := writeFixtureRepository(t)

    rowList := replaceRow(cleanRowList, "| `v4/sample.SampleConfig.Disabled`", "| `v4/sample.SampleConfig.Disabled` | protection | the sample | on | `off:v4/sample.SampleConfig.Disabled`, `env:MELODY_SAMPLE_SIZE` | — | — |")
    expectFailure(t, runCheck(t, rootDirectory, rowList), kindRow, "v4/sample.SampleConfig.Disabled", "a protection is turned off in Go only")

    hardened := replaceRow(cleanRowList, "| `v4/sample.SampleConfig.Disabled`", "| `v4/sample.SampleConfig.Disabled` | protection | the sample | on | `off:v4/sample.SampleConfig.Disabled`, `env:MELODY_SAMPLE_SIZE` | the key only hardens it | — |")
    if failureList := runCheck(t, rootDirectory, hardened); 0 != len(failureList) {
        t.Fatalf("expected a key that hardens to pass, got %+v", failureList)
    }
}

func TestCheck_AnEnvironmentDoorOnARefusalFails(t *testing.T) {
    rowList := append(append([]string{}, cleanRowList...), "| `v4/sample.Read` | refusal | a mode | refused | `env:MELODY_SAMPLE_SIZE` | refused | — |")
    expectFailure(t, runCheck(t, writeFixtureRepository(t), rowList), kindRow, "v4/sample.Read", "operational value only")
}

func TestCheck_AnEnvironmentDoorNamingNoKeyFails(t *testing.T) {
    rowList := replaceRow(cleanRowList, "| `sample.warning`", "| `sample.warning` | warning | a silent misconfiguration | written | `env:MELODY_NOT` | — | — |")
    expectFailure(t, runCheck(t, writeFixtureRepository(t), rowList), kindAnchor, "sample.warning", "no declared env key")
}

func TestCheck_AModeSiteWithoutARowFails(t *testing.T) {
    rootDirectory := writeFixtureRepository(t)

    failureList := runCheck(t, rootDirectory, replaceRow(cleanRowList, "| `v4/sample.Write#1`", ""))
    expectFailure(t, failureList, kindMode, "v4/sample.Write#1", "has no row")

    failureList = runCheck(t, rootDirectory, replaceRow(cleanRowList, "| `v4/sample.sampleFileMode`", ""))
    expectFailure(t, failureList, kindMode, "v4/sample.sampleFileMode", "has no row")
}

func TestCheck_AWarningCodeWithoutARowFails(t *testing.T) {
    rootDirectory := writeFixtureRepository(t)

    expectFailure(t, runCheck(t, rootDirectory, replaceRow(cleanRowList, "| `sample.warning`", "")), kindWarning, "sample.warning", "has no row")
    expectFailure(t, runCheck(t, rootDirectory, replaceRow(cleanRowList, "| `sample.moduleWarning`", "")), kindWarning, "sample.moduleWarning", "has no row")
}

func TestCheck_AnUnresolvableAnchorFails(t *testing.T) {
    rootDirectory := writeFixtureRepository(t)

    rowList := replaceRow(cleanRowList, "| `v4/sample.SampleConfig.Size`", "| `v4/sample.SampleConfig.Size` | limit | memory | 8 | `value:v4/sample.SampleConfig.Size`, `use:v4/sample.SampleConfig.Gone` | class T | — |")
    expectFailure(t, runCheck(t, rootDirectory, rowList), kindAnchor, "v4/sample.SampleConfig.Size", "names no declaration")

    handRow := append(append([]string{}, cleanRowList...), "| `v4/sample.Gone` | protection | — | on | none | by design | — |")
    expectFailure(t, runCheck(t, rootDirectory, handRow), kindAnchor, "v4/sample.Gone", "the key names no declaration")
}

func TestCheck_ADoorFieldNoRowNamesFails(t *testing.T) {
    rowList := replaceRow(cleanRowList, "| `v4/sample.SampleConfig.Disabled`", "")
    expectFailure(t, runCheck(t, writeFixtureRepository(t), rowList), kindDoor, "v4/sample.SampleConfig.Disabled", "no row names it as a door")
}

func TestCheck_ALimitRefusingUnlimitedNeedsAValueDoorAndAReason(t *testing.T) {
    rootDirectory := writeFixtureRepository(t)

    withoutReason := replaceRow(cleanRowList, "| `v4/sample.SampleConfig.Size`", "| `v4/sample.SampleConfig.Size` | limit | memory | 8 | `value:v4/sample.SampleConfig.Size` | — | — |")
    expectFailure(t, runCheck(t, rootDirectory, withoutReason), kindLimit, "v4/sample.SampleConfig.Size", "the reason is empty")

    offOnly := replaceRow(cleanRowList, "| `v4/sample.SampleConfig.Size`", "| `v4/sample.SampleConfig.Size` | limit | memory | 8 | `off:v4/sample.SampleConfig.Size` | class T | — |")
    expectFailure(t, runCheck(t, rootDirectory, offOnly), kindLimit, "v4/sample.SampleConfig.Size", "its door is value:")

    bareClamp := replaceRow(cleanRowList, "| `v4/sample.SampleConfig.Width`", "| `v4/sample.SampleConfig.Width` | limit | memory | 8 | `value:v4/sample.SampleConfig.Size` | class T | — |")
    expectFailure(t, runCheck(t, rootDirectory, bareClamp), kindLimit, "v4/sample.SampleConfig.Width", "clamps at a maximum")

    openUse := replaceRow(cleanRowList, "| `v4/sample.SampleConfig.Open`", "| `v4/sample.SampleConfig.Open` | limit | memory | 8 | `use:v4/sample.SampleConfig.Size` | — | — |")
    expectFailure(t, runCheck(t, rootDirectory, openUse), kindLimit, "v4/sample.SampleConfig.Open", "admits unlimited")
}

func TestCheck_ARepeatedKeyAndAMalformedRowFail(t *testing.T) {
    rootDirectory := writeFixtureRepository(t)

    repeated := append(append([]string{}, cleanRowList...), cleanRowList[0])
    expectFailure(t, runCheck(t, rootDirectory, repeated), kindRow, "v4/sample.SampleConfig.Size", "repeats the key")

    malformed := append(append([]string{}, cleanRowList...), "| `v4/sample.Read` | refusal | short |")
    failureList := runCheck(t, rootDirectory, malformed)
    expectFailure(t, failureList, kindRow, fmt.Sprintf("line %d", 5+len(cleanRowList)), "the table has 7")

    unknownKind := append(append([]string{}, cleanRowList...), "| `v4/sample.Read` | guess | — | — | none | by design | — |")
    expectFailure(t, runCheck(t, rootDirectory, unknownKind), kindRow, "v4/sample.Read", "is none of")

    unclassed := replaceRow(cleanRowList, "| `v4/sample.SampleConfig.Disabled`", "| `v4/sample.SampleConfig.Disabled` | protection | the sample | on | `v4/sample.SampleConfig.Disabled` | — | — |")
    expectFailure(t, runCheck(t, rootDirectory, unclassed), kindRow, "v4/sample.SampleConfig.Disabled", "has no class")
}

func TestMeasure_ReadsWhatTheBandEnumerates(t *testing.T) {
    measured, measureErr := measure(writeFixtureRepository(t), []string{"v4"}, append(os.Environ(), "GOWORK=off", "GOFLAGS=-mod=mod"))
    if nil != measureErr {
        t.Fatalf("measure: %v", measureErr)
    }

    for _, key := range []string{"v4/sample.SampleConfig.Size", "v4/sample.SampleConfig.Width", "v4/sample.SampleConfig.Open", "v4/sample.SampleConfig.Endless", "v4/sample.SampleConfig.Backoff", "v4/sample.namedRule#1", "v4/sample.Write#1", "v4/sample.sampleFileMode", "v4/sample.WriteHelper#1", "v4/sample.modeOf#1", "sample.warning", "sample.moduleWarning"} {
        if _, isItem := measured.itemMap[key]; false == isItem {
            t.Fatalf("expected the item %s, got %v", key, sortedKeyList(measured.itemMap))
        }
    }

    if 12 != len(measured.itemMap) {
        t.Fatalf("expected 12 items (neither the mode handed in as a variable, the mode constant handed to a helper, the access mask nor the zero of an error return is one), got %v", sortedKeyList(measured.itemMap))
    }

    if "v4/sample/sample.go" != strings.Split(measured.developmentSiteMap["v4/sample.Opens"], ":")[0] || "" == measured.developmentSiteMap["v4/sample.Selects"] || "" == measured.developmentSiteMap["v4/sample.Profiles"] || 3 != len(measured.developmentSiteMap) {
        t.Fatalf("expected the comparison, the case clause with the development value and the DebugMode call as sites, got %v", measured.developmentSiteMap)
    }

    if true != measured.itemMap["v4/sample.SampleConfig.Open"].unlimitedAdmitted || true == measured.itemMap["v4/sample.SampleConfig.Size"].unlimitedAdmitted {
        t.Fatalf("expected only the open rule to admit unlimited")
    }
    if true != measured.itemMap["v4/sample.SampleConfig.Width"].hasMaximum {
        t.Fatalf("expected the width rule to clamp")
    }

    for _, key := range []string{"MELODY_SAMPLE_SIZE", "MELODY_MODULE_KEY"} {
        if _, isKey := measured.environmentMap[key]; false == isKey {
            t.Fatalf("expected the env key %s, got %v", key, sortedKeyList(measured.environmentMap))
        }
    }
    if _, isKey := measured.environmentMap["MELODY_NOT"]; true == isKey {
        t.Fatalf("a constant whose name does not end in Key is no env key")
    }

    expectedFieldList := []string{"v4/sample.SampleConfig.Decide", "v4/sample.SampleConfig.Disabled", "v4/sample.SampleConfig.HeadersDisabled", "v4/sample.SampleConfig.Hosts", "v4/sample.SampleConfig.Label", "v4/sample.SampleConfig.Mode", "v4/sample.SampleConfig.Name", "v4/sample.SampleConfig.Namer", "v4/sample.SampleConfig.Order", "v4/sample.SampleConfig.Size", "v4/sample.SampleConfig.Transport", "v4/sample.SampleConfig.Trusted", "v4/sample.SampleConfig.Verbose", "v4/sample.SampleSpecification.Strict"}
    if fieldList := sortedKeyList(measured.doorFieldMap); strings.Join(expectedFieldList, ",") != strings.Join(fieldList, ",") {
        t.Fatalf("expected every bool, enumeration, *Disabled list, limit, function, string, string list, TLS configuration and interface of a configuration or a specification, not the result's, the plain int nor the standard library's duration, got %v", fieldList)
    }

    if _, isEnumerated := measured.enumerationValueMap["v4/sample.SampleConfig.Label"]; true == isEnumerated {
        t.Fatalf("a named string type with no constant is no enumeration, only a wide field")
    }
    if "SampleOrderAscending,SampleOrderDescending" != strings.Join(measured.enumerationValueMap["v4/sample.SampleConfig.Order"], ",") {
        t.Fatalf("expected the order's two constants, got %v", measured.enumerationValueMap["v4/sample.SampleConfig.Order"])
    }
    if "8" != strings.Join(measured.itemMap["v4/sample.SampleConfig.Size"].defaultFigureList, ",") || 0 != len(measured.itemMap["v4/sample.SampleConfig.Backoff"].defaultFigureList) || 0 != len(measured.itemMap["v4/sample.SampleConfig.Endless"].defaultFigureList) {
        t.Fatalf("expected the size rule's default figure and none for the backoff nor a rule whose default is unlimited, got %v", measured.itemMap["v4/sample.SampleConfig.Size"].defaultFigureList)
    }
}

func TestApplyBaseline_HoldsByKindAndKeyAndRefusesAStaleLine(t *testing.T) {
    failureList := []failure{
        {kind: kindLimit, key: "v4/sample.A", message: "the reason is empty"},
        {kind: kindRow, key: "v4/sample.B", message: "the door is none"},
    }
    baselineList := []baselineLine{
        {kind: kindLimit, key: "v4/sample.A", reason: "C2", lineNumber: 1},
        {kind: kindRow, key: "v4/sample.C", reason: "repaired", lineNumber: 2},
        {kind: kindLimit, key: "v4/sample.B", reason: "another kind", lineNumber: 3},
    }

    openList, staleList := applyBaseline(failureList, baselineList)
    if 1 != len(openList) || "v4/sample.B" != openList[0].key {
        t.Fatalf("expected only B open, got %+v", openList)
    }
    if 2 != len(staleList) || 2 != staleList[0].lineNumber || 3 != staleList[1].lineNumber {
        t.Fatalf("expected the lines 2 and 3 stale, got %+v", staleList)
    }
}

func TestReadBaseline_RefusesALineWithoutItsReason(t *testing.T) {
    baselinePath := filepath.Join(t.TempDir(), "defaults.baseline")
    if writeErr := os.WriteFile(baselinePath, []byte("# head\n\nlimit ~ v4/sample.A ~ C2\nrow ~ v4/sample.B ~ \n"), 0o644); nil != writeErr {
        t.Fatalf("write: %v", writeErr)
    }

    if _, readErr := readBaseline(baselinePath); nil == readErr || false == strings.Contains(readErr.Error(), ":4:") {
        t.Fatalf("expected line 4 refused, got %v", readErr)
    }
}

func TestCheck_EveryBoolEnumerationAndDisabledFieldIsADoorUnlessWrittenOff(t *testing.T) {
    rootDirectory := writeFixtureRepository(t)

    withoutRow := replaceRow(cleanRowList, "| `v4/sample.SampleConfig.Trusted`", "")
    failureList := runCheck(t, rootDirectory, withoutRow)
    expectFailure(t, failureList, kindDoor, "v4/sample.SampleConfig.Trusted", "no not-doors line")
    expectFailure(t, failureList, kindDoor, "v4/sample.SampleConfig.Mode", "no not-doors line")
    expectFailure(t, failureList, kindDoor, "v4/sample.SampleConfig.HeadersDisabled", "no not-doors line")

    expectFailure(t, runCheckWithNotDoors(t, rootDirectory, cleanRowList, nil), kindDoor, "v4/sample.SampleConfig.Verbose", "no not-doors line")
}

func TestCheck_ANotDoorLineMustNameAnUncitedCandidate(t *testing.T) {
    rootDirectory := writeFixtureRepository(t)

    stale := append(append([]string{}, cleanNotDoorList...), "v4/sample.SampleConfig.Wait ~ a wait")
    expectFailure(t, runCheckWithNotDoors(t, rootDirectory, cleanRowList, stale), kindDoor, "v4/sample.SampleConfig.Wait", "names no field")

    contradicted := append(append([]string{}, cleanNotDoorList...), "v4/sample.SampleConfig.Trusted ~ loosens nothing")
    expectFailure(t, runCheckWithNotDoors(t, rootDirectory, cleanRowList, contradicted), kindDoor, "v4/sample.SampleConfig.Trusted", "one of the two is wrong")
}

func TestReadNotDoors_RefusesALineWithoutItsReasonAndARepeat(t *testing.T) {
    notDoorPath := filepath.Join(t.TempDir(), "defaults.not-doors")

    if writeErr := os.WriteFile(notDoorPath, []byte("# head\nv4/sample.A ~ prints\nv4/sample.B ~ \n"), 0o644); nil != writeErr {
        t.Fatalf("write: %v", writeErr)
    }
    if _, readErr := readNotDoors(notDoorPath); nil == readErr || false == strings.Contains(readErr.Error(), ":3:") {
        t.Fatalf("expected line 3 refused, got %v", readErr)
    }

    if writeErr := os.WriteFile(notDoorPath, []byte("v4/sample.A ~ prints\nv4/sample.A ~ prints again\n"), 0o644); nil != writeErr {
        t.Fatalf("write: %v", writeErr)
    }
    if _, readErr := readNotDoors(notDoorPath); nil == readErr || false == strings.Contains(readErr.Error(), "repeats line 1") {
        t.Fatalf("expected the repeat refused, got %v", readErr)
    }
}

func TestCheck_ADraftProtectsAgainstCellFails(t *testing.T) {
    rootDirectory := writeFixtureRepository(t)

    drafted := replaceRow(cleanRowList, "| `v4/sample.SampleConfig.Disabled`", "| `v4/sample.SampleConfig.Disabled` | protection | the door: turns it off | on | `off:v4/sample.SampleConfig.Disabled` | — | — |")
    expectFailure(t, runCheck(t, rootDirectory, drafted), kindRow, "v4/sample.SampleConfig.Disabled", "is a draft")

    named := replaceRow(cleanRowList, "| `v4/sample.SampleConfig.Disabled`", "| `v4/sample.SampleConfig.Disabled` | protection | Disabled | on | `off:v4/sample.SampleConfig.Disabled` | — | — |")
    expectFailure(t, runCheck(t, rootDirectory, named), kindRow, "v4/sample.SampleConfig.Disabled", "is a draft")
}

func TestCheck_ALimitWithoutAFigureFails(t *testing.T) {
    rootDirectory := writeFixtureRepository(t)

    blank := replaceRow(cleanRowList, "| `v4/sample.SampleConfig.Size`", "| `v4/sample.SampleConfig.Size` | limit | memory | defaultSize | `value:v4/sample.SampleConfig.Size` | class T | — |")
    expectFailure(t, runCheck(t, rootDirectory, blank), kindLimit, "v4/sample.SampleConfig.Size", "states no figure")

    /* the backoff rule declares no constant default, so a cell without a figure is the band's whole check on it */
    for _, admitted := range []string{"unlimited", "no default: refused when absent"} {
        stated := replaceRow(cleanRowList, "| `v4/sample.SampleConfig.Backoff`", "| `v4/sample.SampleConfig.Backoff` | limit | a retry storm | "+admitted+" | `value:v4/sample.Configure` | class T | — |")
        if failureList := runCheck(t, rootDirectory, stated); 0 != len(failureList) {
            t.Fatalf("expected %q admitted, got %+v", admitted, failureList)
        }
    }
}

func TestCheck_AValueDoorOnAReaderFails(t *testing.T) {
    rowList := replaceRow(cleanRowList, "| `v4/sample.SampleConfig.Size`", "| `v4/sample.SampleConfig.Size` | limit | memory | 8 | `value:v4/sample.SampleConfig.Size`, `value:v4/sample.SizeOf` | class T | — |")
    expectFailure(t, runCheck(t, writeFixtureRepository(t), rowList), kindAnchor, "v4/sample.SampleConfig.Size", "sets none")
}

func TestCheck_AnEnvironmentDoorOnASwitchPasses(t *testing.T) {
    rootDirectory := writeFixtureRepository(t)

    switched := replaceRow(cleanRowList, "| `v4/sample.SampleConfig.Disabled`", "| `v4/sample.SampleConfig.Disabled` | switch | a feature on | on | `off:v4/sample.SampleConfig.Disabled`, `env:MELODY_SAMPLE_SIZE` | — | — |")
    if failureList := runCheck(t, rootDirectory, switched); 0 != len(failureList) {
        t.Fatalf("expected an env door on an operational switch admitted, got %+v", failureList)
    }

    protected := replaceRow(cleanRowList, "| `v4/sample.SampleConfig.Disabled`", "| `v4/sample.SampleConfig.Disabled` | protection | a feature on | on | `off:v4/sample.SampleConfig.Disabled`, `env:MELODY_SAMPLE_SIZE` | — | — |")
    expectFailure(t, runCheck(t, rootDirectory, protected), kindRow, "v4/sample.SampleConfig.Disabled", "a protection is turned off in Go only")
}

func TestCheck_EveryComparisonWithTheDevelopmentValueIsNamedByItsRow(t *testing.T) {
    rootDirectory := writeFixtureRepository(t)

    rowList := replaceRow(cleanRowList, "| `v4/config.EnvironmentDevelopment`", "| `v4/config.EnvironmentDevelopment` | switch | a development aid left open | shut | `env:MELODY_SAMPLE_SIZE` | opens v4/sample.Opens and v4/sample.Profiles | — |")
    expectFailure(t, runCheck(t, rootDirectory, rowList), kindSwitch, "v4/config.EnvironmentDevelopment", "v4/sample.Selects compares with the development environment's value")

    expectFailure(t, runCheck(t, rootDirectory, replaceRow(cleanRowList, "| `v4/config.EnvironmentDevelopment`", "")), kindSwitch, "v4/config.EnvironmentDevelopment", "3 declaration(s) compare")
}

func TestCheck_AModeHandedToAHelperOrReturnedNeedsItsRow(t *testing.T) {
    rootDirectory := writeFixtureRepository(t)

    expectFailure(t, runCheck(t, rootDirectory, replaceRow(cleanRowList, "| `v4/sample.WriteHelper#1`", "")), kindMode, "v4/sample.WriteHelper#1", "has no row")
    expectFailure(t, runCheck(t, rootDirectory, replaceRow(cleanRowList, "| `v4/sample.modeOf#1`", "")), kindMode, "v4/sample.modeOf#1", "has no row")
}

func TestCheck_AnUnexportedDoorAnchorFails(t *testing.T) {
    rowList := replaceRow(cleanRowList, "| `v4/sample.SampleConfig.Backoff`", "| `v4/sample.SampleConfig.Backoff` | limit | a retry storm | 1 | `value:v4/sample.backoffRule` | class T | — |")
    expectFailure(t, runCheck(t, writeFixtureRepository(t), rowList), kindAnchor, "v4/sample.SampleConfig.Backoff", "names an unexported declaration")
}

func TestCheck_EveryEnvironmentKeyIsCitedOrWrittenOff(t *testing.T) {
    rootDirectory := writeFixtureRepository(t)
    uncited := replaceRow(cleanRowList, "| `v4/sample.sampleFileMode`", "| `v4/sample.sampleFileMode` | mode | a world-readable file | 0640 | none | the owner's | — |")

    expectFailure(t, runCheck(t, rootDirectory, uncited), kindDoor, "env:MELODY_MODULE_KEY", "no row cites it as an env: door")

    if failureList := runCheckWithNotDoors(t, rootDirectory, uncited, append(append([]string{}, cleanNotDoorList...), "env:MELODY_MODULE_KEY ~ names the module")); 0 != len(failureList) {
        t.Fatalf("expected a written-off key to pass, got %+v", failureList)
    }

    expectFailure(t, runCheckWithNotDoors(t, rootDirectory, cleanRowList, append(append([]string{}, cleanNotDoorList...), "env:MELODY_MODULE_KEY ~ names the module")), kindDoor, "env:MELODY_MODULE_KEY", "a row cites as a door")
    expectFailure(t, runCheckWithNotDoors(t, rootDirectory, cleanRowList, append(append([]string{}, cleanNotDoorList...), "env:MELODY_GONE ~ gone")), kindDoor, "env:MELODY_GONE", "names no declared env key")
}

func TestCheck_AWideFieldIsADoorUnlessWrittenOff(t *testing.T) {
    rootDirectory := writeFixtureRepository(t)

    for _, field := range []string{"Decide", "Hosts", "Transport", "Namer", "Name"} {
        notDoorList := []string{}
        for _, line := range cleanNotDoorList {
            if false == strings.HasPrefix(line, "v4/sample.SampleConfig."+field+" ~") {
                notDoorList = append(notDoorList, line)
            }
        }
        expectFailure(t, runCheckWithNotDoors(t, rootDirectory, cleanRowList, notDoorList), kindDoor, "v4/sample.SampleConfig."+field, "no not-doors line")
    }
}

func TestCheck_ANotDoorLineOnAnEnumerationNamesEveryValue(t *testing.T) {
    rootDirectory := writeFixtureRepository(t)

    notDoorList := []string{}
    for _, line := range cleanNotDoorList {
        if true == strings.HasPrefix(line, "v4/sample.SampleConfig.Order ~") {
            line = "v4/sample.SampleConfig.Order ~ the order of a listing, SampleOrderAscending by default"
        }
        notDoorList = append(notDoorList, line)
    }

    expectFailure(t, runCheckWithNotDoors(t, rootDirectory, cleanRowList, notDoorList), kindDoor, "v4/sample.SampleConfig.Order", "without naming its value SampleOrderDescending")
}

func TestCheck_AnEnvironmentDoorOnAProtectionNeedsTheHardensSentence(t *testing.T) {
    rowList := replaceRow(cleanRowList, "| `v4/sample.SampleConfig.Disabled`", "| `v4/sample.SampleConfig.Disabled` | protection | the sample | on | `off:v4/sample.SampleConfig.Disabled`, `env:MELODY_SAMPLE_SIZE` | the key hardens or loosens it | — |")

    expectFailure(t, runCheck(t, writeFixtureRepository(t), rowList), kindRow, "v4/sample.SampleConfig.Disabled", "a protection is turned off in Go only")
}

func TestCheck_ADebugModeCallIsADevelopmentSite(t *testing.T) {
    rowList := replaceRow(cleanRowList, "| `v4/config.EnvironmentDevelopment`", "| `v4/config.EnvironmentDevelopment` | switch | a development aid left open | shut | `env:MELODY_SAMPLE_SIZE` | opens v4/sample.Opens and v4/sample.Selects | — |")

    expectFailure(t, runCheck(t, writeFixtureRepository(t), rowList), kindSwitch, "v4/config.EnvironmentDevelopment", "v4/sample.Profiles")
}

func TestCheck_ALimitDefaultCellStatesTheRulesDefault(t *testing.T) {
    rootDirectory := writeFixtureRepository(t)

    wrong := replaceRow(cleanRowList, "| `v4/sample.SampleConfig.Size`", "| `v4/sample.SampleConfig.Size` | limit | memory | 80 min 8 | `value:v4/sample.SampleConfig.Size` | class T | — |")
    expectFailure(t, runCheck(t, rootDirectory, wrong), kindLimit, "v4/sample.SampleConfig.Size", "does not state the rule's default")

    for _, cell := range []string{"inherited: SampleConfig.Width, 8", "absent: the Width, 8 min 1"} {
        inherited := replaceRow(cleanRowList, "| `v4/sample.SampleConfig.Size`", "| `v4/sample.SampleConfig.Size` | limit | memory | "+cell+" | `value:v4/sample.SampleConfig.Size` | class T | — |")
        if failureList := runCheck(t, rootDirectory, inherited); 0 != len(failureList) {
            t.Fatalf("expected the cell %q naming the rule it inherits and its default to pass, got %+v", cell, failureList)
        }
    }

    staleInherited := replaceRow(cleanRowList, "| `v4/sample.SampleConfig.Size`", "| `v4/sample.SampleConfig.Size` | limit | memory | inherited: SampleConfig.Width, 64 | `value:v4/sample.SampleConfig.Size` | class T | — |")
    expectFailure(t, runCheck(t, rootDirectory, staleInherited), kindLimit, "v4/sample.SampleConfig.Size", "does not state the default of the rule it names")

    unnamedInherited := replaceRow(cleanRowList, "| `v4/sample.SampleConfig.Size`", "| `v4/sample.SampleConfig.Size` | limit | memory | inherited: the width's 64 | `value:v4/sample.SampleConfig.Size` | class T | — |")
    expectFailure(t, runCheck(t, rootDirectory, unnamedInherited), kindLimit, "v4/sample.SampleConfig.Size", "names no rule the band knows")

    inheritedBackoff := replaceRow(cleanRowList, "| `v4/sample.SampleConfig.Backoff`", "| `v4/sample.SampleConfig.Backoff` | limit | a retry storm | inherited: the provider's, 1s doubling | `value:v4/sample.Configure` | class T | — |")
    if failureList := runCheck(t, rootDirectory, inheritedBackoff); 0 != len(failureList) {
        t.Fatalf("expected a backoff's inherited curve not compared, got %+v", failureList)
    }
}

func TestInheritedSourceFigureList_ReadsTheRuleTheCellNames(t *testing.T) {
    measured := &inventory{itemMap: map[string]item{
        "v4/other.ClientConfig.Timeout":    {kind: kindLimit, defaultFigureList: []string{"30s"}},
        "v4/sample.SampleConfig.Width":     {kind: kindLimit, defaultFigureList: []string{"8"}},
        "v4/sample.RequestOptions.Timeout": {kind: kindLimit, defaultFigureList: []string{"9s"}},
    }}

    for _, testCase := range []struct {
        rowKey   string
        cell     string
        expected string
    }{
        {"v4/sample.RequestOptions.Timeout", "absent: ClientConfig.Timeout, 30s", "30s"},
        {"v4/sample.RequestOptions.Timeout", "absent: the Timeout, 30s", ""},
        {"v4/sample.SampleConfig.Size", "inherited: the Width, 8", "8"},
        {"v4/sample.SampleConfig.Size", "inherited: the Widths, 8", ""},
    } {
        if actual := strings.Join(measured.inheritedSourceFigureList(testCase.rowKey, testCase.cell), ","); testCase.expected != actual {
            t.Fatalf("row %s cell %q: expected %q, got %q", testCase.rowKey, testCase.cell, testCase.expected, actual)
        }
    }
}

func TestCheck_ANotDoorLineNamesAnEnumerationValueWhole(t *testing.T) {
    rootDirectory := writeFixtureRepository(t)

    notDoorList := []string{}
    for _, line := range cleanNotDoorList {
        if true == strings.HasPrefix(line, "v4/sample.SampleConfig.Order ~") {
            line = "v4/sample.SampleConfig.Order ~ the order of a listing, SampleOrderAscending or SampleOrderDescendingStable"
        }
        notDoorList = append(notDoorList, line)
    }

    expectFailure(t, runCheckWithNotDoors(t, rootDirectory, cleanRowList, notDoorList), kindDoor, "v4/sample.SampleConfig.Order", "without naming its value SampleOrderDescending")
}

func TestMergeNotDoors_RefusesAFieldWrittenOffInBothFiles(t *testing.T) {
    merged, mergeErr := mergeNotDoors([]notDoorLine{{field: "v4/sample.A", reason: "prints", lineNumber: 2}}, []notDoorLine{{field: "v4/sample.B", reason: "names", lineNumber: 3}})
    if nil != mergeErr || 2 != len(merged) {
        t.Fatalf("expected two lines merged, got %v %v", merged, mergeErr)
    }

    _, mergeErr = mergeNotDoors([]notDoorLine{{field: "v4/sample.A", reason: "prints", lineNumber: 2}}, []notDoorLine{{field: "v4/sample.A", reason: "names", lineNumber: 3}})
    if nil == mergeErr || false == strings.Contains(mergeErr.Error(), "written off in the not-doors file too") {
        t.Fatalf("expected the repeat refused, got %v", mergeErr)
    }
}

func TestDefaultFigureSpellings_WritesEveryFormARowMayUse(t *testing.T) {
    for _, testCase := range []struct {
        cell     string
        figure   []string
        expected bool
    }{
        {"30s min 1s", []string{"30s"}, true},
        {"300s", []string{"30s"}, false},
        {"1 min 30s", []string{"30s"}, false},
        {"10_000 min 1", []string{"10000", "10_000"}, true},
        {"1 MiB, min 1", []string{"1048576", "1_048_576", "1024 KiB", "1 MiB"}, true},
        {"8 MiB min 1", []string{"8"}, false},
        {"16 KiB", []string{"16"}, false},
        {"8 bytes", []string{"8"}, false},
        {"8 entries min 1", []string{"8"}, true},
        {"8, then 8 MiB", []string{"8"}, true},
    } {
        if actual := cellHoldsFigure(testCase.cell, testCase.figure); testCase.expected != actual {
            t.Fatalf("cell %q figures %v: expected %v", testCase.cell, testCase.figure, testCase.expected)
        }
    }

    if "1_048_576" != groupedDecimal(1048576) || "8" != groupedDecimal(8) || "10_000" != groupedDecimal(10000) {
        t.Fatalf("expected the grouping of a Go literal")
    }
}

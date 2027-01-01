package wiring

import (
    "os"
    "path/filepath"
    "strings"
    "testing"
)

func TestImportAliasTable_DisambiguatesPackagesSharingABaseName(t *testing.T) {
    importAliases := newImportAliasTable()

    firstAlias := importAliases.alias("github.com/acme/app/billing/contract")
    secondAlias := importAliases.alias("github.com/acme/app/shipping/contract")
    thirdAlias := importAliases.alias("github.com/acme/app/audit/contract")

    if firstAlias == secondAlias || firstAlias == thirdAlias || secondAlias == thirdAlias {
        t.Fatalf("expected distinct aliases, got %q, %q and %q", firstAlias, secondAlias, thirdAlias)
    }

    if firstAlias != importAliases.alias("github.com/acme/app/billing/contract") {
        t.Fatalf("expected the alias of a path to be stable")
    }
}

func TestImportAliasTable_DoesNotCollideWithAReservedAlias(t *testing.T) {
    importAliases := newImportAliasTable()

    importAliases.reserve(containerContractImportPath, containerContractImportAlias)

    alias := importAliases.alias("github.com/acme/app/containercontract")

    if containerContractImportAlias == alias {
        t.Fatalf("expected the reserved alias to be left alone, got %q", alias)
    }
}

func TestImportAliasTable_StepsOverTheEmittedIdentifiers(t *testing.T) {
    cases := map[string]string{
        "github.com/acme/app/resolver":      "resolver2",
        "github.com/acme/app/registrar":     "registrar2",
        "github.com/acme/app/configuration": "configuration2",
        "github.com/acme/app/zeroValue":     "zeroValue2",
        "github.com/acme/app/uint32":        "uint322",
        "github.com/acme/app/int":           "int2",
        "github.com/acme/app/bool":          "bool2",
        "github.com/acme/app/float64":       "float642",
        "github.com/acme/app/string":        "string2",
        "github.com/acme/app/any":           "any2",
        "github.com/acme/app/error":         "error2",
        "github.com/acme/app/nil":           "nil2",
    }

    for importPath, expected := range cases {
        importAliases := newImportAliasTable()
        if alias := importAliases.alias(importPath); expected != alias {
            t.Fatalf("expected %q to alias as %q, got %q", importPath, expected, alias)
        }
    }
}

func TestImportAliasTable_StepsOverAGoKeywordBase(t *testing.T) {
    importAliases := newImportAliasTable()

    if alias := importAliases.alias("github.com/acme/app/interface"); "interface2" != alias {
        t.Fatalf("expected the keyword base to be suffixed, got %q", alias)
    }
}

func TestSanitizeAlias_ProducesAUsableIdentifier(t *testing.T) {
    cases := map[string]string{
        "domain":   "domain",
        "go-kit":   "go_kit",
        "v3":       "v3",
        "2fa":      "pkg2fa",
        "some.pkg": "some_pkg",
    }

    for input, expected := range cases {
        if expected != sanitizeAlias(input) {
            t.Fatalf("expected %q to sanitize to %q, got %q", input, expected, sanitizeAlias(input))
        }
    }
}

func TestRenderType_SwapsTheSourceQualifierForTheGeneratedAlias(t *testing.T) {
    importAliases := newImportAliasTable()
    importAliases.reserve("github.com/acme/app/billing/contract", "billingcontract")

    rendered := renderType(
        &referencedType{
            Expression: "contract.Logger",
            Qualifier:  "contract",
            ImportPath: "github.com/acme/app/billing/contract",
        },
        importAliases,
    )

    if "billingcontract.Logger" != rendered {
        t.Fatalf("unexpected rendering %q", rendered)
    }
}

func TestRenderType_KeepsThePointerPrefix(t *testing.T) {
    importAliases := newImportAliasTable()
    importAliases.reserve("github.com/acme/app/domain", "domain")

    rendered := renderType(
        &referencedType{
            Expression: "*domain.UserService",
            Qualifier:  "domain",
            ImportPath: "github.com/acme/app/domain",
            IsPointer:  true,
        },
        importAliases,
    )

    if "*domain.UserService" != rendered {
        t.Fatalf("unexpected rendering %q", rendered)
    }
}

func TestRenderType_LeavesABuiltinTypeAlone(t *testing.T) {
    if "string" != renderType(&referencedType{Expression: "string"}, newImportAliasTable()) {
        t.Fatalf("expected a builtin type to render unchanged")
    }
}

func TestScalarAccessorAndConversion_PairUpPerType(t *testing.T) {
    cases := []struct {
        typeReference   *referencedType
        accessor        string
        needsConversion bool
    }{
        {&referencedType{Expression: "string"}, "Text()", false},
        {&referencedType{Expression: "bool"}, "Bool()", false},
        {&referencedType{Expression: "int"}, "Int()", false},
        {&referencedType{Expression: "int64"}, "Int()", true},
        {&referencedType{Expression: "float64"}, "Float()", false},
        {&referencedType{Expression: "float32"}, "Float()", true},
        {&referencedType{Expression: "time.Duration", Qualifier: "time", ImportPath: "time"}, "Duration()", false},
        {&referencedType{Expression: "stdtime.Duration", Qualifier: "stdtime", ImportPath: "time"}, "Duration()", false},
        {&referencedType{Expression: "time.Duration", Qualifier: "time", ImportPath: "example.com/faketime"}, "Int()", true},
    }

    for _, testCase := range cases {
        accessor := scalarAccessor(testCase.typeReference)

        if testCase.accessor != accessor {
            t.Fatalf("unexpected accessor for %s: %q", testCase.typeReference.Expression, accessor)
        }

        if testCase.needsConversion != scalarNeedsConversion(testCase.typeReference) {
            t.Fatalf("unexpected conversion decision for %s", testCase.typeReference.Expression)
        }
    }
}

func TestScalarNarrowingRange_GuardsFloat32(t *testing.T) {
    bounds, hasRange := scalarNarrowingRange("float32")
    if false == hasRange {
        t.Fatalf("expected float32 to carry a narrowing range")
    }

    expectedLower := "-" + mathImportAlias + ".MaxFloat32"
    expectedUpper := mathImportAlias + ".MaxFloat32"
    if expectedLower != bounds.lowerBound || expectedUpper != bounds.upperBound {
        t.Fatalf("unexpected float32 bounds %q and %q", bounds.lowerBound, bounds.upperBound)
    }

    if _, hasWideRange := scalarNarrowingRange("float64"); true == hasWideRange {
        t.Fatalf("expected float64 to need no narrowing range")
    }
}

func TestImportAliasTable_StepsOverEveryScalarTypeName(t *testing.T) {
    importAliases := newImportAliasTable()

    for scalarName := range scalarTypeNames {
        if false == importAliases.takenAlias[scalarName] {
            t.Fatalf("expected the alias table to step over the scalar type name %q", scalarName)
        }
    }
}

func TestImportAliasTable_ReserveIdentifierPushesTheBaseIntoTheSuffixedForm(t *testing.T) {
    importAliases := newImportAliasTable()
    importAliases.reserveIdentifier("register")

    if alias := importAliases.alias("github.com/acme/app/register"); "register2" != alias {
        t.Fatalf("expected the reserved function name to push the alias onto register2, got %q", alias)
    }
}

func TestAssignVariableNames_StepsOverTheEmittedIdentifiers(t *testing.T) {
    importAliases := newImportAliasTable()

    constructor := &scannedConstructor{
        ImportPath: "github.com/acme/app/service",
        ReturnType: &referencedType{Expression: "service.Pool", Qualifier: "service", ImportPath: "github.com/acme/app/service"},
    }

    resolvedArguments := []*resolvedArgument{
        {argument: &constructorArgument{Name: "any", Type: &referencedType{Expression: "contract.Logger", Qualifier: "contract", ImportPath: "github.com/acme/app/contract"}}},
        {argument: &constructorArgument{Name: "port", Type: &referencedType{Expression: "uint16"}, IsScalar: true}},
    }

    assignVariableNames(constructor, resolvedArguments, importAliases)

    if "any2" != resolvedArguments[0].variableName {
        t.Fatalf("expected the local named after the predeclared any to step onto any2, got %q", resolvedArguments[0].variableName)
    }

    if "port" != resolvedArguments[1].variableName {
        t.Fatalf("expected an ordinary parameter name to stay put, got %q", resolvedArguments[1].variableName)
    }
}

func TestAssignVariableNames_KeepsTheParameterLocalOfAScalarFreeOfAnotherArgument(t *testing.T) {
    importAliases := newImportAliasTable()

    constructor := &scannedConstructor{
        ImportPath: "github.com/acme/app/service",
        ReturnType: &referencedType{Expression: "service.Pool", Qualifier: "service", ImportPath: "github.com/acme/app/service"},
    }

    resolvedArguments := []*resolvedArgument{
        {argument: &constructorArgument{Name: "host", Type: &referencedType{Expression: "string"}, IsScalar: true}},
        {argument: &constructorArgument{Name: "hostParameter", Type: &referencedType{Expression: "string"}, IsScalar: true}},
        {argument: &constructorArgument{Name: "configurationErr", Type: &referencedType{Expression: "string"}, IsScalar: true}},
    }

    assignVariableNames(constructor, resolvedArguments, importAliases)

    if "host" != resolvedArguments[0].variableName || "hostParameter2" != resolvedArguments[1].variableName || "configurationErr2" != resolvedArguments[2].variableName {
        t.Fatalf("expected hostParameter and configurationErr stepped over, got %q %q %q", resolvedArguments[0].variableName, resolvedArguments[1].variableName, resolvedArguments[2].variableName)
    }
}

func TestRender_HandsAContextParameterTheResolutionContext(t *testing.T) {
    golden, readErr := os.ReadFile(filepath.FromSlash(fixtureGoldenFile))
    if nil != readErr {
        t.Fatalf("read the golden file: %v", readErr)
    }

    source := string(golden)
    if false == strings.Contains(source, "ctx := resolver.Runtime().Context()") || false == strings.Contains(source, "runtimeInstance := resolver.Runtime()") {
        t.Fatal("expected the context and the runtime handed from the resolution")
    }

    if true == strings.Contains(source, "FromResolverByType[context.Context]") || true == strings.Contains(source, "FromResolverByType[containercontract.Runtime]") || true == strings.Contains(source, "FromResolverByType[melodycontainercontract.Runtime]") {
        t.Fatal("expected no by-type lookup of the context or the runtime")
    }
}

func TestImportAliasTable_SuffixesADirectoryNamedInit(t *testing.T) {
    importAliases := newImportAliasTable()

    if alias := importAliases.alias("github.com/acme/app/init"); "init2" != alias {
        t.Fatalf("expected an init directory, which the import clause refuses as a name, to be suffixed, got %q", alias)
    }
}

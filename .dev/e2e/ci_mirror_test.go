package main

import (
    "os"
    "path/filepath"
    "regexp"
    "strings"
    "testing"
)

/* the live job of ci.yml runs outside the local gate, so a test renamed in all.sh and left in ci.yml fails only in ci; each list is read as text from both files and compared, and every name has to be declared by a test file of the package it runs in */
func TestCiLiveJob_NamesTheSameExampleTestsAsTheGateInTheSameOrder(t *testing.T) {
    gateContent, gateErr := os.ReadFile(filepath.Join("..", "validate", "all.sh"))
    if nil != gateErr {
        t.Fatalf("read all.sh: %v", gateErr)
    }

    ciContent, ciErr := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "ci.yml"))
    if nil != ciErr {
        t.Fatalf("read ci.yml: %v", ciErr)
    }

    for _, testCase := range []struct {
        gateVariable  string
        packageFolder string
        declaredIn    string
    }{
        {gateVariable: "LIVE_V4_EXAMPLE_TEST_NAME_LIST_STRING", packageFolder: "./config", declaredIn: filepath.Join("v4", ".example", "config")},
        {gateVariable: "LIVE_V4_EXAMPLE_REPOSITORY_TEST_NAME_LIST_STRING", packageFolder: "./repository", declaredIn: filepath.Join("v4", ".example", "repository")},
        {gateVariable: "LIVE_V4_EXAMPLE_PRODUCT_DOOR_TEST_NAME_LIST_STRING", packageFolder: "./handler/product", declaredIn: filepath.Join("v4", ".example", "handler", "product")},
    } {
        gateMatch := regexp.MustCompile(`(?m)^` + testCase.gateVariable + `="([^"]*)"`).FindSubmatch(gateContent)
        if nil == gateMatch {
            t.Fatalf("expected all.sh to declare %s", testCase.gateVariable)
        }

        gateNames := strings.Fields(string(gateMatch[1]))

        ciMatch := regexp.MustCompile(`(?s)\(cd v4/\.example && bash "\$\{GITHUB_WORKSPACE\}/\.dev/validate/named-test\.sh" ` + regexp.QuoteMeta(testCase.packageFolder) + ` \\\n(.*?)\)`).FindSubmatch(ciContent)
        if nil == ciMatch {
            t.Fatalf("expected the live job of ci.yml to run named-test.sh over v4/.example %s", testCase.packageFolder)
        }

        ciNames := strings.Fields(strings.ReplaceAll(string(ciMatch[1]), `\`, " "))

        if strings.Join(gateNames, " ") != strings.Join(ciNames, " ") {
            t.Fatalf("the live job of ci.yml and all.sh name different %s tests:\nall.sh: %v\nci.yml: %v", testCase.packageFolder, gateNames, ciNames)
        }

        requireDeclared(t, filepath.Join("..", "..", testCase.declaredIn), gateNames)
    }

    migrationPattern := regexp.MustCompile(`named-test\.sh"? \./migration (Test\w+)`)
    gateMigration := migrationPattern.FindSubmatch(gateContent)
    ciMigration := migrationPattern.FindSubmatch(ciContent)
    if nil == gateMigration || nil == ciMigration || string(gateMigration[1]) != string(ciMigration[1]) {
        t.Fatalf("expected all.sh and ci.yml to name the same migration test, got %q and %q", gateMigration, ciMigration)
    }

    for _, example := range []string{".example", filepath.Join("v3", ".example"), filepath.Join("v4", ".example")} {
        requireDeclared(t, filepath.Join("..", "..", example, "migration"), []string{string(gateMigration[1])})
    }
}

func requireDeclared(t *testing.T, folder string, names []string) {
    t.Helper()

    testFiles, globErr := filepath.Glob(filepath.Join(folder, "*_test.go"))
    if nil != globErr || 0 == len(testFiles) {
        t.Fatalf("expected the test files of %s, got %v %v", folder, testFiles, globErr)
    }

    declared := ""
    for _, testFile := range testFiles {
        content, readErr := os.ReadFile(testFile)
        if nil != readErr {
            t.Fatalf("read %s: %v", testFile, readErr)
        }

        declared += string(content)
    }

    for _, name := range names {
        if false == strings.Contains(declared, "func "+name+"(") {
            t.Fatalf("the gate and ci.yml name %s, which no test file of %s declares", name, folder)
        }
    }
}

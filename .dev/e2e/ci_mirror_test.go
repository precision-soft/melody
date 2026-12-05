package main

import (
    "os"
    "path/filepath"
    "regexp"
    "strings"
    "testing"
)

/* the live job of ci.yml runs outside the local gate, so a test renamed in all.sh and left in ci.yml fails only in ci; the two lists are read as text and compared, and every name has to be declared by a test file of the example's config package */
func TestCiLiveJob_NamesTheSameV4ExampleTestsAsTheGateInTheSameOrder(t *testing.T) {
    gateContent, gateErr := os.ReadFile(filepath.Join("..", "validate", "all.sh"))
    if nil != gateErr {
        t.Fatalf("read all.sh: %v", gateErr)
    }

    gateMatch := regexp.MustCompile(`(?m)^LIVE_V4_EXAMPLE_TEST_NAME_LIST_STRING="([^"]*)"`).FindSubmatch(gateContent)
    if nil == gateMatch {
        t.Fatalf("expected all.sh to declare LIVE_V4_EXAMPLE_TEST_NAME_LIST_STRING")
    }

    gateNames := strings.Fields(string(gateMatch[1]))

    ciContent, ciErr := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "ci.yml"))
    if nil != ciErr {
        t.Fatalf("read ci.yml: %v", ciErr)
    }

    ciMatch := regexp.MustCompile(`(?s)\(cd v4/\.example && bash "\$\{GITHUB_WORKSPACE\}/\.dev/validate/named-test\.sh" \./config \\\n(.*?)\)`).FindSubmatch(ciContent)
    if nil == ciMatch {
        t.Fatalf("expected the live job of ci.yml to run named-test.sh over v4/.example/config")
    }

    ciNames := strings.Fields(strings.ReplaceAll(string(ciMatch[1]), `\`, " "))

    if strings.Join(gateNames, " ") != strings.Join(ciNames, " ") {
        t.Fatalf("the live job of ci.yml and all.sh name different tests:\nall.sh: %v\nci.yml: %v", gateNames, ciNames)
    }

    testFiles, globErr := filepath.Glob(filepath.Join("..", "..", "v4", ".example", "config", "*_test.go"))
    if nil != globErr || 0 == len(testFiles) {
        t.Fatalf("expected the example's config test files, got %v %v", testFiles, globErr)
    }

    declared := ""
    for _, testFile := range testFiles {
        content, readErr := os.ReadFile(testFile)
        if nil != readErr {
            t.Fatalf("read %s: %v", testFile, readErr)
        }

        declared += string(content)
    }

    for _, name := range gateNames {
        if false == strings.Contains(declared, "func "+name+"(") {
            t.Fatalf("the gate and ci.yml name %s, which no test file of v4/.example/config declares", name)
        }
    }
}

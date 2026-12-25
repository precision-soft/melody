package wiring

import (
    "os"
    "path/filepath"
    "testing"
)

func writeFixtureFile(t *testing.T, projectDirectory string, relativePath string, content string) {
    t.Helper()

    fullPath := filepath.Join(projectDirectory, relativePath)
    if mkdirErr := os.MkdirAll(filepath.Dir(fullPath), 0o755); nil != mkdirErr {
        t.Fatalf("mkdir: %v", mkdirErr)
    }

    if writeErr := os.WriteFile(fullPath, []byte(content), 0o644); nil != writeErr {
        t.Fatalf("write: %v", writeErr)
    }
}

func bindSetWithPackage(importPath string, directory string) *BindSet {
    bindSet := NewBindSet()
    bindSet.Package(importPath, directory)

    return bindSet
}

func scanSource(t *testing.T, files map[string]string) *scanOutcome {
    t.Helper()

    projectDirectory := t.TempDir()
    for relativePath, content := range files {
        writeFixtureFile(t, projectDirectory, relativePath, content)
    }

    scanResult, scanErr := scanBinding(scanRequest{ProjectDirectory: projectDirectory, PackageBinding: NewBindSet().Package("github.com/acme/app/domain", "domain")})
    if nil != scanErr {
        t.Fatalf("scan: %v", scanErr)
    }

    return scanResult
}

func resolveLifetime(t *testing.T, constructor *scannedConstructor) error {
    t.Helper()

    bindSet := NewBindSet()
    _, _, resolveErr := resolveArguments(constructor, bindSet.Package("github.com/acme/app/domain", "domain"), &GenerateRequest{BindSet: bindSet}, make(map[string]bool), &GenerateReport{GlobalBindReach: make(map[string][]string)})

    return resolveErr
}

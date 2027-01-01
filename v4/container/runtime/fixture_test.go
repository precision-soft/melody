package runtime

import (
    "context"
    "errors"
    "go/ast"
    "io/fs"
    "os"
    "path/filepath"
    "strings"
    "testing"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
)

type bootServiceProbe struct{}

type bootScopedServiceProbe struct{}

type failingBootCloser struct{}

func (instance *failingBootCloser) Close() error {
    return errors.New("boot closer failed")
}

func (instance *failingBootCloser) CloseWithContext(closeContext context.Context) error {
    return errors.New("boot closer failed")
}

type phaseProbe struct {
    kind containercontract.Kind
}

type cyclingScopedProbe struct{}

func calleeName(function ast.Expr) string {
    switch typed := ast.Unparen(function).(type) {
    case *ast.IndexExpr:
        return calleeName(typed.X)
    case *ast.IndexListExpr:
        return calleeName(typed.X)
    case *ast.SelectorExpr:
        return typed.Sel.Name
    case *ast.Ident:
        return typed.Name
    }

    return ""
}

func fourthMajorSourceList(t *testing.T) []string {
    t.Helper()

    sourceList := []string{}

    collect := func(root string, insideMajor func(path string) bool) {
        walkErr := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
            if nil != err {
                return err
            }

            if true == entry.IsDir() && ("vendor" == entry.Name() || "node_modules" == entry.Name() || ".git" == entry.Name()) {
                return filepath.SkipDir
            }

            if false == entry.IsDir() && true == strings.HasSuffix(path, ".go") && true == insideMajor(path) {
                sourceList = append(sourceList, path)
            }

            return nil
        })
        if nil != walkErr {
            t.Fatalf("walk %s: %v", root, walkErr)
        }
    }

    collect(filepath.Join("..", ".."), func(path string) bool { return true })

    integrationRoot := filepath.Join("..", "..", "..", "integrations")
    if _, statErr := os.Stat(integrationRoot); nil == statErr {
        collect(integrationRoot, func(path string) bool {
            return true == strings.Contains(filepath.ToSlash(path), "/v4/")
        })
    }

    if 100 > len(sourceList) {
        t.Fatalf("expected the fourth major's sources, found %d files", len(sourceList))
    }

    return sourceList
}

/* nilableScope embeds the interface so a nil pointer of this type is a typed nil that still satisfies containercontract.Scope */
type nilableScope struct {
    containercontract.Scope
}

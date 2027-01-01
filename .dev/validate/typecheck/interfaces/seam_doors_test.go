package main

import (
    "os"
    "path/filepath"
    "reflect"
    "testing"
)

/* the doors a seam token guards, one fixture: a function, a method on a pointer receiver, a promoted method, and none of an ordinary first parameter, of a Token outside a seam package, of an unexported door or of an internal package. */
func TestListSeamDoors_ReadsTheDoorsASeamTokenGuards(t *testing.T) {
    moduleDirectory := t.TempDir()
    fileMap := map[string]string{
        "go.mod": "module example.com/seamfixture\n\ngo 1.25\n",
        "internal/bootseam/seam.go": `package bootseam

type Token struct{ valid bool }
`,
        "internal/plain/plain.go": `package plain

type Token struct{}
`,
        "root.go": `package seamfixture

import (
    "example.com/seamfixture/internal/bootseam"
    "example.com/seamfixture/internal/plain"
)

func Install(token bootseam.Token, name string) {}

func Ordinary(name string) {}

func NotASeam(token plain.Token) {}

func hidden(token bootseam.Token) {}

type door struct{}

func (instance *door) Enter(token bootseam.Token) {}

type Event struct {
    door
}

type Kernel struct{}

func (instance *Kernel) Mark(token bootseam.Token) {}

func (instance *Kernel) Serve() {}
`,
        "sub/sub.go": `package sub

import "example.com/seamfixture/internal/bootseam"

func Verify(token bootseam.Token) error { return nil }
`,
    }

    for relativePath, content := range fileMap {
        absolutePath := filepath.Join(moduleDirectory, relativePath)
        if mkdirErr := os.MkdirAll(filepath.Dir(absolutePath), 0o755); nil != mkdirErr {
            t.Fatalf("create %s: %v", filepath.Dir(absolutePath), mkdirErr)
        }
        if writeErr := os.WriteFile(absolutePath, []byte(content), 0o644); nil != writeErr {
            t.Fatalf("write %s: %v", absolutePath, writeErr)
        }
    }

    doorList, listErr := listSeamDoors(moduleDirectory, fixtureEnvironment())
    if nil != listErr {
        t.Fatalf("list the fixture's seam doors: %v", listErr)
    }

    expected := []string{"(*Event).Enter", "(*Kernel).Mark", "(*door).Enter", "./sub.Verify", "Event.Enter", "Install", "Kernel.Mark"}
    if false == reflect.DeepEqual(expected, doorList) {
        t.Fatalf("wanted %v, got %v", expected, doorList)
    }
}

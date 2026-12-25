package exception

import (
    "testing"
)

type nilCheckProbe struct {
    value string
}

type nilCheckProbeInterface interface {
    Probe() string
}

func (instance *nilCheckProbe) Probe() string {
    return instance.value
}

func TestIsNil_ReadsATypedNilOfEveryNilableKindAsNil(t *testing.T) {
    var nilPointer *nilCheckProbe
    var nilInterface nilCheckProbeInterface
    var nilMap map[string]string
    var nilSlice []string
    var nilChannel chan int
    var nilFunction func()
    var nilProbeBehindInterface nilCheckProbeInterface = nilPointer
    var interfaceInInterface any = nilProbeBehindInterface

    cases := map[string]any{
        "untyped nil":            nil,
        "pointer":                nilPointer,
        "interface":              nilInterface,
        "map":                    nilMap,
        "slice":                  nilSlice,
        "channel":                nilChannel,
        "function":               nilFunction,
        "interface in interface": interfaceInInterface,
    }

    for name, value := range cases {
        if false == IsNil(value) {
            t.Fatalf("expected the %s to read as nil", name)
        }
    }
}

func TestIsNil_ANonNilValueAndAZeroStructAreNotNil(t *testing.T) {
    cases := map[string]any{
        "zero struct":    nilCheckProbe{},
        "pointer":        &nilCheckProbe{},
        "empty map":      map[string]string{},
        "empty slice":    []string{},
        "channel":        make(chan int),
        "function":       func() {},
        "zero integer":   0,
        "empty string":   "",
        "false":          false,
        "pointer to nil": new(*nilCheckProbe),
    }

    for name, value := range cases {
        if true == IsNil(value) {
            t.Fatalf("expected the %s not to read as nil", name)
        }
    }
}

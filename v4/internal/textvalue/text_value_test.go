package textvalue

import (
    "fmt"
    "runtime/debug"
    "testing"
)

type textValueHolder struct {
    Children map[string]any
}

/* the stack is bounded so a recursion regression ends the binary in milliseconds instead of growing a gigabyte */
func boundTextValueStack() func() {
    previous := debug.SetMaxStack(64 << 20)

    return func() {
        debug.SetMaxStack(previous)
    }
}

func TestRender_RendersAnAcyclicValueAsFmtDoes(t *testing.T) {
    shared := map[string]any{"a": 1}
    value := map[string]any{
        "nested": map[string]any{"b": []any{1, "two", 3.5}},
        "holder": textValueHolder{Children: map[string]any{"c": true}},
        "bytes":  []byte("xyz"),
        "first":  shared,
        "second": shared,
        "error":  fmt.Errorf("refused"),
    }

    if fmt.Sprintf("%v", value) != Render(value) {
        t.Fatalf("expected an acyclic value rendered exactly as fmt renders it, got %q against %q", Render(value), fmt.Sprintf("%v", value))
    }
}

func TestRender_MarksAMapThatHoldsItself(t *testing.T) {
    defer boundTextValueStack()()

    cyclic := map[string]any{"name": "loop"}
    cyclic["self"] = cyclic

    if "map[name:loop self:<cycle>]" != Render(cyclic) {
        t.Fatalf("expected the map closing the cycle rendered as the marker, got %q", Render(cyclic))
    }
}

func TestRender_MarksACycleClosedThroughAStructField(t *testing.T) {
    defer boundTextValueStack()()

    cyclic := map[string]any{}
    cyclic["node"] = textValueHolder{Children: cyclic}

    if "map[node:<cycle>]" != Render(cyclic) {
        t.Fatalf("expected the struct holding the cycle rendered as the marker, got %q", Render(cyclic))
    }
}

func TestRender_MarksASliceThatHoldsItself(t *testing.T) {
    defer boundTextValueStack()()

    cyclic := []any{"first", nil}
    cyclic[1] = cyclic

    if "[first <cycle>]" != Render(cyclic) {
        t.Fatalf("expected the slice closing the cycle rendered as the marker, got %q", Render(cyclic))
    }
}

func TestRender_KeepsTheAmpersandOfATopLevelPointerToACyclicMap(t *testing.T) {
    defer boundTextValueStack()()

    cyclic := map[string]any{}
    cyclic["self"] = cyclic

    if "&map[self:<cycle>]" != Render(&cyclic) {
        t.Fatalf("expected the top-level pointer printed as fmt prints it, got %q", Render(&cyclic))
    }
}

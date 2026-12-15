package bag

import (
    "testing"
)

func TestStringMapStringString_CopiesAndErrors(t *testing.T) {
    parameterBag := NewParameterBag()

    parameterBag.Set(
        "headers",
        map[string]string{
            "X-Test": "a",
        },
    )

    value, exists, err := StringMapStringString(parameterBag, "headers")
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }
    if false == exists {
        t.Fatalf("expected exists true")
    }
    if "a" != value["X-Test"] {
        t.Fatalf("expected %q", "a")
    }

    value["X-Test"] = "changed"

    valueAgain, exists, err := StringMapStringString(parameterBag, "headers")
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }
    if false == exists {
        t.Fatalf("expected exists true")
    }
    if "a" != valueAgain["X-Test"] {
        t.Fatalf("expected deep copy")
    }

    parameterBag.Set("bad", 123)
    _, exists, err = StringMapStringString(parameterBag, "bad")
    if false == exists {
        t.Fatalf("expected exists true")
    }
    if nil == err {
        t.Fatalf("expected error")
    }
}

func TestStringMapStringString_ATypedNilMapSetInTheBagReportsUnset(t *testing.T) {
    parameterBag := NewParameterBag()
    parameterBag.Set("labels", map[string]string(nil))

    if values, exists, err := StringMapStringString(parameterBag, "labels"); true == exists || nil != values || nil != err {
        t.Fatalf("expected a typed-nil map set in the bag reported unset, got %v, %v, %v", values, exists, err)
    }
}

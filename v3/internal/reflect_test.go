package internal

import (
    "encoding/json"
    "reflect"
    "testing"
)

func TestCanReflectValueBeNil_AnswersForEveryReferenceKind(t *testing.T) {
    var nillableProbe = []any{
        make(chan int),
        func() {},
        map[string]string{},
        &struct{}{},
        []string{},
    }

    for _, probe := range nillableProbe {
        if false == CanReflectValueBeNil(reflect.ValueOf(probe)) {
            t.Fatalf("expected the kind of %T to be reported as nillable", probe)
        }
    }

    /* an interface kind is only reachable through a reflect.Value built from a pointer's element, because reflect.ValueOf unwraps the interface it is handed */
    var interfaceHolder struct {
        field any
    }

    interfaceValue := reflect.ValueOf(&interfaceHolder).Elem().Field(0)
    if reflect.Interface != interfaceValue.Kind() {
        t.Fatalf("expected the probe to carry an interface kind, got %v", interfaceValue.Kind())
    }

    if false == CanReflectValueBeNil(interfaceValue) {
        t.Fatalf("expected an interface kind to be reported as nillable")
    }
}

func TestCanReflectValueBeNil_ValueKindsAreNotNillable(t *testing.T) {
    for _, probe := range []any{0, int64(0), 0.0, "", false, struct{}{}, [2]int{}} {
        if true == CanReflectValueBeNil(reflect.ValueOf(probe)) {
            t.Fatalf("expected the kind of %T not to be reported as nillable", probe)
        }
    }
}

func TestJsonTagName_AnswersTheNameEncodingJsonWrites(t *testing.T) {
    type payload struct {
        Untagged  string
        OnlyComma string `json:",omitempty"`
        Plain     string `json:"plain,omitempty"`
        Symbols   string `json:"a/b.c-d$%"`
        Dash      string `json:"-,"`
        Unicode   string `json:"preț"`
        Quote     string `json:"it's"`
        Backslash string `json:"a\\b"`
        Symbol    string `json:"10€"`
    }

    encoded, encodeErr := json.Marshal(payload{OnlyComma: "set", Plain: "set"})
    if nil != encodeErr {
        t.Fatalf("unexpected error: %v", encodeErr)
    }

    written := map[string]string{}
    if decodeErr := json.Unmarshal(encoded, &written); nil != decodeErr {
        t.Fatalf("unexpected error: %v", decodeErr)
    }

    payloadType := reflect.TypeOf(payload{})
    if payloadType.NumField() != len(written) {
        t.Fatalf("expected a key for each field, got %s", encoded)
    }

    for index := 0; index < payloadType.NumField(); index++ {
        field := payloadType.Field(index)

        name := JsonTagName(field)
        if "" == name {
            name = field.Name
        }

        if _, exists := written[name]; false == exists {
            t.Errorf("expected the name encoding/json writes for %s, got %q of %s", field.Name, name, encoded)
        }
    }
}

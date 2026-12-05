package contract

import (
    "testing"
)

func TestActorData_MarshalsWithCamelCaseKeysOnly(t *testing.T) {
    decoded := marshalledObject(t, fullActorData())
    delete(decoded, "attributes")
    delete(decoded["impersonator"].(map[string]any), "attributes")

    if 5 != len(marshalledObject(t, fullActorData())) {
        t.Fatalf("expected the five keys of the actor, got %v", marshalledObject(t, fullActorData()))
    }

    requireCamelCaseKeys(t, decoded, "actor")
}

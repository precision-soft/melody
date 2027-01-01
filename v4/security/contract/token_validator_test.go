package contract

import (
    "testing"
    "time"
)

func TestClaims_MarshalsWithCamelCaseKeysOnly(t *testing.T) {
    claims := Claims{
        UserIdentifier:   "user-7",
        Roles:            []string{"ROLE_USER"},
        IssuedAt:         time.Unix(1000, 0).UTC(),
        DeviceIdentifier: "phone",
        Scope:            map[string]any{"tenant": "acme"},
        Attributes:       map[string]any{"name": "Alice"},
        OriginatingActor: fullActorData(),
    }

    decoded := marshalledObject(t, claims)
    delete(decoded["attributes"].(map[string]any), "name")
    delete(decoded["originatingActor"].(map[string]any), "attributes")
    delete(decoded["originatingActor"].(map[string]any)["impersonator"].(map[string]any), "attributes")

    if 7 != len(marshalledObject(t, claims)) {
        t.Fatalf("expected the seven keys of the claims, got %v", marshalledObject(t, claims))
    }

    requireCamelCaseKeys(t, decoded, "claims")
}

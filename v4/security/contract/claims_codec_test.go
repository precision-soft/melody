package contract

import (
    "errors"
    "testing"
    "time"

    serializercontract "github.com/precision-soft/melody/v4/serializer/contract"
)

func TestEncodeClaims_RoundTripsThroughDecodeClaimsWithTheMarker(t *testing.T) {
    claims := Claims{
        UserIdentifier:   "user-1",
        Roles:            []string{"ROLE_USER"},
        IssuedAt:         time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC),
        DeviceIdentifier: "device-1",
        OriginatingActor: &ActorData{Identifier: "user-1", Type: "user", Impersonator: &ActorData{Identifier: "admin", Type: "user"}},
    }

    encoded, encodeErr := EncodeClaims(claims)
    if nil != encodeErr {
        t.Fatalf("unexpected encode error: %v", encodeErr)
    }
    if `{"_melody":4,` != string(encoded[:len(`{"_melody":4,`)]) {
        t.Fatalf("expected the entry to begin with the marker, got %s", encoded)
    }

    decoded, decodeErr := DecodeClaims(encoded)
    if nil != decodeErr {
        t.Fatalf("unexpected decode error: %v", decodeErr)
    }
    if "user-1" != decoded.UserIdentifier || "device-1" != decoded.DeviceIdentifier || false == claims.IssuedAt.Equal(decoded.IssuedAt) || nil == decoded.OriginatingActor || nil == decoded.OriginatingActor.Impersonator || "admin" != decoded.OriginatingActor.Impersonator.Identifier {
        t.Fatalf("expected the claims round-tripped, got %+v", decoded)
    }
}

func TestDecodeClaims_AKeyInAnotherCaseIsIgnored(t *testing.T) {
    decoded, decodeErr := DecodeClaims([]byte(`{"_melody":4,"UserIdentifier":"intruder","DeviceIdentifier":"d","roles":["ROLE_USER"],"originatingActor":{"Identifier":"x"}}`))
    if nil != decodeErr {
        t.Fatalf("unexpected decode error: %v", decodeErr)
    }

    if "" != decoded.UserIdentifier || "" != decoded.DeviceIdentifier || nil == decoded.OriginatingActor || "" != decoded.OriginatingActor.Identifier {
        t.Fatalf("expected every key in another case ignored, got %+v", decoded)
    }
}

func TestDecodeClaims_AnEntryWithoutTheMarkerOrWithAnotherVersionIsRefused(t *testing.T) {
    for _, payload := range []string{
        `{"userIdentifier":"user-1","roles":["ROLE_USER"]}`,
        `{"UserIdentifier":"user-1","Roles":["ROLE_USER"]}`,
        `{"_melody":3,"userIdentifier":"user-1"}`,
        `{"_melody":5,"userIdentifier":"user-1"}`,
    } {
        decoded, decodeErr := DecodeClaims([]byte(payload))
        if false == errors.Is(decodeErr, serializercontract.ErrFormatVersionRefused) || "" != decoded.UserIdentifier {
            t.Fatalf("%s: expected the entry refused, got %+v %v", payload, decoded, decodeErr)
        }
    }
}

//go:build go1.27 && goexperiment.jsonv2

package audit

import (
    "encoding/json"
    "encoding/json/jsontext"
    "strings"
    "testing"
)

type encoderFormSecret struct {
    token string `audit:"redact"`
}

func (instance encoderFormSecret) MarshalJSONTo(encoder *jsontext.Encoder) error {
    return encoder.WriteToken(jsontext.String(instance.token))
}

func TestRedactTag_HonoredInATypeThatWritesItselfToTheEncoder(t *testing.T) {
    type row struct {
        Value encoderFormSecret `bun:"value"`
    }

    encoded, encodeErr := json.Marshal(ChangeSet(row{}, row{Value: encoderFormSecret{token: "plain-secret"}}))
    if nil != encodeErr {
        t.Fatal(encodeErr)
    }
    if false == strings.Contains(string(encoded), `"value"`) || true == strings.Contains(string(encoded), "plain-secret") {
        t.Fatalf("expected the column masked, got %s", encoded)
    }
}

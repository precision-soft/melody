//go:build go1.27 && goexperiment.jsonv2

package exactjson

import (
    "encoding/json"
    jsonv2 "encoding/json/v2"
)

/* unmarshalByExactNames is json.Unmarshal without its match of a key in another case, which would take a member of the embedded map or raw value for a field */
func unmarshalByExactNames(payload []byte, target any) error {
    return jsonv2.Unmarshal(payload, target, json.DefaultOptionsV1(), jsonv2.MatchCaseInsensitiveNames(false))
}

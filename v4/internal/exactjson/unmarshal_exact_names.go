//go:build !go1.27 || !goexperiment.jsonv2

package exactjson

import "encoding/json"

/* no encoding/json of these builds embeds a map or a raw value, so no walk asks for exact names */
func unmarshalByExactNames(payload []byte, target any) error {
    return json.Unmarshal(payload, target)
}

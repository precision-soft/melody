package cache

import (
    "encoding/json"

    cachecontract "github.com/precision-soft/melody/v4/cache/contract"
)

/* NewJsonSerializer stores the value as a bare json document and decodes it into the type the reader names. */
func NewJsonSerializer() cachecontract.Serializer {
    return &JsonSerializer{}
}

type JsonSerializer struct{}

func (instance *JsonSerializer) Serialize(value any) ([]byte, error) {
    return json.Marshal(value)
}

func (instance *JsonSerializer) Deserialize(payload []byte, target any) error {
    return json.Unmarshal(payload, target)
}

var _ cachecontract.Serializer = (*JsonSerializer)(nil)

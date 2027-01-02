package internal

import (
    "encoding/json"
    "reflect"
    "strings"
    "unicode"
)

func CanReflectValueBeNil(value reflect.Value) bool {
    switch value.Kind() {
    case reflect.Chan:
        return true
    case reflect.Func:
        return true
    case reflect.Interface:
        return true
    case reflect.Map:
        return true
    case reflect.Pointer:
        return true
    case reflect.Slice:
        return true
    default:
        return false
    }
}

const jsonTagNameProbe = "JsonTagNameProbe"

/* JsonTagName answers the name a field's json tag gives it, empty where encoding/json refuses the name and the field keeps its Go name. The versions of encoding/json differ on a name that holds a quote, a backslash or a symbol, so such a tag is asked of the one the build runs. */
func JsonTagName(field reflect.StructField) string {
    name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
    if "" == name || true == isPlainJsonTagName(name) {
        return name
    }

    probeType := reflect.StructOf([]reflect.StructField{{Name: jsonTagNameProbe, Type: reflect.TypeOf(""), Tag: field.Tag}})
    probe := reflect.New(probeType).Elem()
    probe.Field(0).SetString("set")

    encoded, encodeErr := json.Marshal(probe.Interface())
    if nil != encodeErr {
        return ""
    }

    written := map[string]json.RawMessage{}
    if decodeErr := json.Unmarshal(encoded, &written); nil != decodeErr {
        return ""
    }

    for key := range written {
        if jsonTagNameProbe != key {
            return key
        }
    }

    return ""
}

/* isPlainJsonTagName answers whether every version of encoding/json takes the name as it is written */
func isPlainJsonTagName(name string) bool {
    for _, character := range name {
        if false == strings.ContainsRune("!#$%&()*+-./:;<=>?@[]^_{|}~ ", character) &&
            false == unicode.IsLetter(character) &&
            false == unicode.IsDigit(character) {
            return false
        }
    }

    return true
}

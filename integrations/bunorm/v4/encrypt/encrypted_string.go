package encrypt

import (
    "bytes"
    "database/sql/driver"
    "encoding/hex"
    "encoding/json"
    "fmt"
    "log/slog"
    "reflect"
    "strings"

    "github.com/precision-soft/melody/v4/exception"
    "github.com/uptrace/bun/schema"
)

const redactedPlaceholder = "<redacted>"

/* EncryptedColumn marks every encrypted column type, the generic instantiations included. A consumer such as the audit trail's auto-redaction matches this interface, since each generic instantiation is a distinct reflect.Type. */
type EncryptedColumn interface {
    encryptedColumn()
}

/* EncryptedString is a column sealed under the default cipher with a random nonce, written as gcm1; a bound column is an EncryptedStringFor over a SealBindingReference, and this type reads a bound seal as ErrSealBound. */
type EncryptedString string

func (instance EncryptedString) encryptedColumn() {}

func (instance EncryptedString) String() string {
    return redactedPlaceholder
}

/* Format answers every verb that reaches it, the numeric ones included, with the redacted rendering. %p and %w never reach it, since fmt prints the operand by reflection first, and a value in an unexported field of a struct rendered with %v is walked by reflection with no method called. */
func (instance EncryptedString) Format(state fmt.State, verb rune) {
    _, _ = state.Write([]byte(redactedPlaceholder))
}

func (instance EncryptedString) LogValue() slog.Value {
    return slog.StringValue(redactedPlaceholder)
}

func (instance EncryptedString) MarshalJSON() ([]byte, error) {
    return json.Marshal(redactedPlaceholder)
}

/* UnmarshalJSON refuses the redaction placeholder MarshalJSON writes, so a round-tripped document cannot seal the placeholder over the secret. Any other string is the plaintext, and a json null leaves the value untouched. */
func (instance *EncryptedString) UnmarshalJSON(data []byte) error {
    return unmarshalEncryptedJson(instance, data)
}

func (instance EncryptedString) Value() (driver.Value, error) {
    return instance.sealUnder(processCipherSource{})
}

/* AppendQuery is what bun asks before Value: a query over a dialect of Module.BindDialect seals under that module's cipher, any other under the process-wide one. */
func (instance EncryptedString) AppendQuery(gen schema.QueryGen, buffer []byte) ([]byte, error) {
    return appendColumn(gen, buffer, instance)
}

func (instance EncryptedString) sealUnder(source cipherSource) (driver.Value, error) {
    cipherInstance, cipherErr := source.cipherByName(defaultCipherName)
    if nil != cipherErr {
        return nil, cipherErr
    }

    encoded, encryptErr := sealColumnValue(cipherInstance, string(instance), false)
    if nil != encryptErr {
        return nil, encryptErr
    }

    return []byte(encoded), nil
}

func (instance *EncryptedString) Scan(source any) error {
    return instance.scanUnder(processCipherSource{}, source)
}

func (instance *EncryptedString) scanUnder(source cipherSource, value any) error {
    raw, isNull, decodeErr := scanRaw(value)
    if nil != decodeErr {
        return decodeErr
    }

    if true == isNull {
        *instance = ""
        return nil
    }

    cipherInstance, cipherErr := source.cipherByName(defaultCipherName)
    if nil != cipherErr {
        return cipherErr
    }

    plaintext, plaintextErr := cipherInstance.Decrypt(raw)
    if nil != plaintextErr {
        return plaintextErr
    }

    *instance = EncryptedString(plaintext)

    return nil
}

func scanRaw(source any) (string, bool, error) {
    if nil == source {
        return "", true, nil
    }

    switch typed := source.(type) {
    case string:
        return sealOfByteaHexText(typed)
    case []byte:
        return sealOfByteaHexText(string(typed))
    default:
        return "", false, exception.NewError("encrypted string scan received an unsupported type", nil, nil)
    }
}

const byteaHexPrefix = `\x`

/* byteaHexSealPrefix is the start of a seal as bun's postgres dialect writes the []byte a column type's Value answers: a bytea literal in hex. A text or varchar column cannot hold the seal's NUL glue and keeps that literal as its characters, and a lookup's candidates, formatted the same way, compare equal to them */
var byteaHexSealPrefix = byteaHexPrefix + hex.EncodeToString([]byte(markerFamily))

/* sealOfByteaHexText answers the seal a postgres text column holds in its bytea hex form, and any other value as read; a hex form that does not decode is damage, never plaintext, as a marked body that does not parse is */
func sealOfByteaHexText(raw string) (string, bool, error) {
    if false == strings.HasPrefix(raw, byteaHexSealPrefix) {
        return raw, false, nil
    }

    /* a character(n) column answers the hex blank-padded to its width */
    decoded, decodeErr := hex.DecodeString(strings.TrimRight(raw[len(byteaHexPrefix):], " "))
    if nil != decodeErr {
        return "", false, exception.NewError("encrypted column holds a seal in bytea hex form that does not decode", nil, decodeErr)
    }

    return string(decoded), false, nil
}

func unmarshalEncryptedJson[T ~string](instance *T, data []byte) error {
    decoded, present, decodeErr := decodeEncryptedJson(data, instance)
    if nil != decodeErr {
        return decodeErr
    }

    if true == present {
        *instance = T(decoded)
    }

    return nil
}

/* columnTypeOf names the column type of a pointer receiver for a refusal; it is asked in the refusal branches alone, so a successful decode pays nothing for it. */
func columnTypeOf(column any) string {
    return reflect.TypeOf(column).Elem().String()
}

/* decodeEncryptedJson answers the decoded plaintext and whether one was present, a json null carrying none. The redaction placeholder is refused, naming the column type. */
func decodeEncryptedJson(data []byte, column any) (string, bool, error) {
    /* a json null is read as the absent value whatever whitespace surrounds it, as encoding/json reads it; handed to Unmarshal padded, it would decode into an empty string and clear the column */
    if "null" == string(bytes.TrimSpace(data)) {
        return "", false, nil
    }

    var decoded string
    if unmarshalErr := json.Unmarshal(data, &decoded); nil != unmarshalErr {
        return "", false, exception.NewError("encrypted column json value is not a string", map[string]any{"type": columnTypeOf(column)}, unmarshalErr)
    }

    if redactedPlaceholder == decoded {
        return "", false, exception.NewError(
            "a redacted encrypted value cannot be decoded back into an encrypted column; MarshalJSON removed the plaintext",
            map[string]any{"type": columnTypeOf(column)},
            nil,
        )
    }

    return decoded, true, nil
}

func errCipherNotConfigured() error {
    return exception.NewError("no cipher is installed; register the encrypt module with a Cipher", nil, nil)
}

var _ driver.Valuer = EncryptedString("")
var _ json.Unmarshaler = (*EncryptedString)(nil)
var _ EncryptedColumn = EncryptedString("")

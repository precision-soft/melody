package encrypt

import (
    "database/sql/driver"
    "encoding/json"
    "fmt"
    "log/slog"

    "github.com/uptrace/bun/schema"
)

/* EncryptedDeterministicString is EncryptedString with the nonce derived from the plaintext, so the column answers an equality lookup; see the README. */
type EncryptedDeterministicString string

func (instance EncryptedDeterministicString) encryptedColumn() {}

func (instance EncryptedDeterministicString) String() string {
    return redactedPlaceholder
}

/* Format answers every verb that reaches it, the numeric ones included, with the redacted rendering; its limits are on EncryptedString.Format. */
func (instance EncryptedDeterministicString) Format(state fmt.State, verb rune) {
    _, _ = state.Write([]byte(redactedPlaceholder))
}

func (instance EncryptedDeterministicString) LogValue() slog.Value {
    return slog.StringValue(redactedPlaceholder)
}

func (instance EncryptedDeterministicString) MarshalJSON() ([]byte, error) {
    return json.Marshal(redactedPlaceholder)
}

/* UnmarshalJSON refuses the redaction placeholder MarshalJSON writes and decodes any other string, for the reason on EncryptedString.UnmarshalJSON. */
func (instance *EncryptedDeterministicString) UnmarshalJSON(data []byte) error {
    return unmarshalEncryptedJson(instance, data)
}

func (instance EncryptedDeterministicString) Value() (driver.Value, error) {
    return instance.sealUnder(processCipherSource{})
}

/* AppendQuery is what bun asks before Value: a query over a dialect of Module.BindDialect seals under that module's cipher, any other under the process-wide one. */
func (instance EncryptedDeterministicString) AppendQuery(gen schema.QueryGen, buffer []byte) ([]byte, error) {
    return appendColumn(gen, buffer, instance)
}

func (instance EncryptedDeterministicString) sealUnder(source cipherSource) (driver.Value, error) {
    cipherInstance, cipherErr := source.cipherByName(defaultCipherName)
    if nil != cipherErr {
        return nil, cipherErr
    }

    encoded, encryptErr := sealColumnValue(cipherInstance, string(instance), true)
    if nil != encryptErr {
        return nil, encryptErr
    }

    return []byte(encoded), nil
}

func (instance *EncryptedDeterministicString) Scan(source any) error {
    return instance.scanUnder(processCipherSource{}, source)
}

func (instance *EncryptedDeterministicString) scanUnder(source cipherSource, value any) error {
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

    *instance = EncryptedDeterministicString(plaintext)

    return nil
}

var _ driver.Valuer = EncryptedDeterministicString("")
var _ json.Unmarshaler = (*EncryptedDeterministicString)(nil)
var _ EncryptedColumn = EncryptedDeterministicString("")

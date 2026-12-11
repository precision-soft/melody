package contract

/* Serializer turns a cached value into the payload the backend stores, and a payload back into the type the reader names. */
type Serializer interface {
    Serialize(value any) ([]byte, error)

    Deserialize(payload []byte, target any) error
}

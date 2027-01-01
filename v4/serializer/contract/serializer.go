package contract

/* Serializer transforms values to and from their bytes for one media type, safe for concurrent use. */
type Serializer interface {
    Serialize(value any) ([]byte, error)

    Deserialize(payload []byte, target any) error

    ContentType() string
}

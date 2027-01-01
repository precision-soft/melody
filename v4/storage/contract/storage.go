package contract

import (
    "io"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
)

type PutOptions struct {
    ContentType string
}

/* GetOptions is what a Get may ask beyond the key; the zero value reads the whole object. An implementation answers an option it does not know by refusing nothing, so a caller that depends on an option added after this major's tag checks the backend's version. */
type GetOptions struct {
    Range ByteRange
}

/* StatOptions is what one Stat declares beside its key; it has no field yet, so that one can be added after the tag where a parameter could not. */
type StatOptions struct{}

/* DeleteOptions is what one Delete declares beside its key; it has no field yet, so that one can be added after the tag where a parameter could not. */
type DeleteOptions struct{}

/* ByteRange names a part of an object, Length bytes from Offset; see .documentation/package/STORAGE.md. */
type ByteRange struct {
    Offset int64
    Length int64
}

/* ObjectInfo is what a storage knows about an object without reading it. */
type ObjectInfo struct {
    Size        int64
    ContentType string
    ModifiedAt  time.Time
    EntityTag   string
    Key         string
}

/* Object is a stored object opened for reading, whose Body the caller closes exactly once. */
type Object struct {
    Body io.ReadCloser
    Info ObjectInfo
}

/* PresignOptions declares a presigned url; the zero value is a download link of the default expiry. */
type PresignOptions struct {
    /* Expiry is how long the url is honoured, read against PresignExpiryRule: 15m when left out, at least 1s, at most 7 days, the longest a SigV4 presigned url is signed for, unlimited refused, since the url is a bearer credential to the object. A value is applied in whole seconds. */
    Expiry bound.Duration

    /* Method is the http method the url is signed for: http.MethodGet, a download, when left out; http.MethodPut signs an upload of the key, which binds neither a content type nor a size. Any other method is refused with ErrPresignUnsupported. */
    Method string
}

/* Storage stores objects under keys; see .documentation/package/STORAGE.md. */
type Storage interface {
    /* Put stores the reader's bytes under the key. A non-negative size is a declaration the backend verifies, refusing a short or long stream; a negative size means the length is unknown, as http.Request.ContentLength uses it, and nothing is verified. */
    Put(runtimeInstance containercontract.Runtime, key string, reader io.Reader, size int64, options PutOptions) error

    /* Get opens the object under the key for reading and answers it with its info. */
    Get(runtimeInstance containercontract.Runtime, key string, options GetOptions) (Object, error)

    /* Stat answers what the storage knows about the object under the key, opening no body. It refuses exactly what Get refuses, by the same causes, and answers the Info a Get would answer at that instant. */
    Stat(runtimeInstance containercontract.Runtime, key string, options StatOptions) (ObjectInfo, error)

    Delete(runtimeInstance containercontract.Runtime, key string, options DeleteOptions) error

    /* PresignedUrl answers a url that carries its own authorization, for a client that reads or writes the object straight at the backend. A backend that cannot sign, or cannot sign the method asked, answers an error whose chain carries ErrPresignUnsupported. Whether the object exists is not asked. */
    PresignedUrl(runtimeInstance containercontract.Runtime, key string, options PresignOptions) (string, error)
}

package contract

import (
    containercontract "github.com/precision-soft/melody/v4/container/contract"
)

/* Catalog serves the patterns Translate renders; a catalog of its own validates what it holds with translation.ValidatePattern, as MapCatalog and the json loader do, so a malformed select or plural is refused where it is added rather than answered as Translate's error at each call. */
type Catalog interface {
    Locale() string

    Get(messageId string, domain string) (string, bool)
}

/* LoadOptions is what one Load is asked beside its runtime; empty today. */
type LoadOptions struct{}

type Loader interface {
    Load(runtimeInstance containercontract.Runtime, options LoadOptions) ([]Catalog, error)
}

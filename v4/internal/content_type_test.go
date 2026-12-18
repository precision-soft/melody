package internal

import (
    "strings"
    "testing"
)

func TestContentTypeByExtension_ResolvesIcoAndIsCaseInsensitive(t *testing.T) {
    icoType := ContentTypeByExtension(".ico")
    if false == strings.HasPrefix(icoType, "image/") {
        t.Fatalf("expected an image content type for .ico, got %q", icoType)
    }

    if ContentTypeByExtension(".ICO") != icoType {
        t.Fatalf("expected case-insensitive resolution for .ICO, got %q want %q", ContentTypeByExtension(".ICO"), icoType)
    }

    if "" == ContentTypeByExtension(".svg") {
        t.Fatalf("expected a content type for .svg, got empty")
    }
}

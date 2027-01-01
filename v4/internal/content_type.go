package internal

import (
    "mime"
    "strings"
)

/* ContentTypeByExtension answers the content type of a file extension: the operating system's mime table first, then a fallback table, so a minimal image without one still serves the common web types; "" for an extension neither knows */
func ContentTypeByExtension(extension string) string {
    contentType := mime.TypeByExtension(extension)
    if "" != contentType {
        return contentType
    }

    return fallbackContentTypeByExtension[strings.ToLower(extension)]
}

var fallbackContentTypeByExtension = map[string]string{
    ".7z":          "application/x-7z-compressed",
    ".aac":         "audio/aac",
    ".avif":        "image/avif",
    ".bmp":         "image/bmp",
    ".css":         "text/css; charset=utf-8",
    ".csv":         "text/csv; charset=utf-8",
    ".doc":         "application/msword",
    ".docx":        "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
    ".flac":        "audio/flac",
    ".gif":         "image/gif",
    ".gz":          "application/gzip",
    ".htm":         "text/html; charset=utf-8",
    ".html":        "text/html; charset=utf-8",
    ".ico":         "image/x-icon",
    ".jpeg":        "image/jpeg",
    ".jpg":         "image/jpeg",
    ".js":          "text/javascript; charset=utf-8",
    ".json":        "application/json",
    ".m4a":         "audio/mp4",
    ".map":         "application/json",
    ".md":          "text/markdown; charset=utf-8",
    ".mjs":         "text/javascript; charset=utf-8",
    ".mov":         "video/quicktime",
    ".mp3":         "audio/mpeg",
    ".mp4":         "video/mp4",
    ".mpeg":        "video/mpeg",
    ".oga":         "audio/ogg",
    ".ogg":         "audio/ogg",
    ".ogv":         "video/ogg",
    ".odp":         "application/vnd.oasis.opendocument.presentation",
    ".ods":         "application/vnd.oasis.opendocument.spreadsheet",
    ".odt":         "application/vnd.oasis.opendocument.text",
    ".otf":         "font/otf",
    ".pdf":         "application/pdf",
    ".png":         "image/png",
    ".ppt":         "application/vnd.ms-powerpoint",
    ".pptx":        "application/vnd.openxmlformats-officedocument.presentationml.presentation",
    ".rar":         "application/vnd.rar",
    ".rtf":         "application/rtf",
    ".svg":         "image/svg+xml",
    ".tar":         "application/x-tar",
    ".tif":         "image/tiff",
    ".tiff":        "image/tiff",
    ".ttf":         "font/ttf",
    ".txt":         "text/plain; charset=utf-8",
    ".wasm":        "application/wasm",
    ".wav":         "audio/wav",
    ".weba":        "audio/webm",
    ".webm":        "video/webm",
    ".webmanifest": "application/manifest+json",
    ".webp":        "image/webp",
    ".woff":        "font/woff",
    ".woff2":       "font/woff2",
    ".xls":         "application/vnd.ms-excel",
    ".xlsx":        "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
    ".xml":         "text/xml; charset=utf-8",
    ".zip":         "application/zip",
}

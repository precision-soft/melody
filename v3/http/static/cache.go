package static

/* buildCacheControlValue answers zero as max-age=0; a negative value, which the constructor never lets through, answers no header. A private answer keeps the file out of a shared cache, which would hand an admitted client's copy to any other. */
func buildCacheControlValue(maxAge int, private bool) string {
    if 0 > maxAge {
        return ""
    }

    if true == private {
        return "private, max-age=" + formatContentLength(int64(maxAge))
    }

    return "public, max-age=" + formatContentLength(int64(maxAge))
}

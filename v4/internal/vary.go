package internal

import (
    nethttp "net/http"
    "strings"
)

/* AddVaryField adds field to the response's Vary, once whatever the case, and leaves a Vary of "*" alone, since it already names every field */
func AddVaryField(headers nethttp.Header, field string) {
    for _, existing := range headers.Values("Vary") {
        for _, token := range strings.Split(existing, ",") {
            trimmedToken := strings.TrimSpace(token)
            if "*" == trimmedToken || true == strings.EqualFold(trimmedToken, field) {
                return
            }
        }
    }

    headers.Add("Vary", field)
}

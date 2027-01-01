package internal

import (
    nethttp "net/http"
)

/* StatusAllowsBody answers false for the final statuses net/http writes no body for */
func StatusAllowsBody(statusCode int) bool {
    return nethttp.StatusNoContent != statusCode && nethttp.StatusNotModified != statusCode
}

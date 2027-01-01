package validation

import (
    "math"
    "strconv"
)

/* compareFloat64ToIntBound answers -1, 0 or 1 as the float stands to the integer bound, exactly at every magnitude, where float64(bound) would round a bound above 2^53. NaN never reaches it; a float outside the int64 range is decided by sign, and inside it the truncation and its fractional remainder are exact. */
func compareFloat64ToIntBound(actual float64, bound int) int {
    if actual < -9223372036854775808.0 {
        return -1
    }

    if actual >= 9223372036854775808.0 {
        return 1
    }

    truncated := int64(actual)
    boundValue := int64(bound)

    if truncated > boundValue {
        return 1
    }

    if truncated < boundValue {
        return -1
    }

    fraction := actual - float64(truncated)
    if 0 < fraction {
        return 1
    }
    if 0 > fraction {
        return -1
    }

    return 0
}

/* contextFloat answers a refused float as the context carries it: a NaN or an infinity as its text, which the json encoder refuses as a number, so the refusal's body still encodes */
func contextFloat(actual float64) any {
    if true == math.IsNaN(actual) || true == math.IsInf(actual, 0) {
        return strconv.FormatFloat(actual, 'g', -1, 64)
    }

    return actual
}

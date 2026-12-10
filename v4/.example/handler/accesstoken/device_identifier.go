package accesstoken

import (
    "fmt"
)

/* DeviceIdentifierMaximumBytesCeiling is the most a deployment may bound a device identifier to */
const DeviceIdentifierMaximumBytesCeiling = 255

func deviceIdentifierRefusal(maximumBytes int) string {
    return fmt.Sprintf("deviceIdentifier must be 1 to %d characters of letters, digits, dot, underscore or hyphen", maximumBytes)
}

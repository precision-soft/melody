package rueidis

import (
    "context"

    "github.com/precision-soft/melody/integrations/rueidis/v4/internal/storefailure"
)

/* storeCouldNotAnswer is storefailure.CouldNotAnswer for a caller whose own context and connection are not what ended the call */
func storeCouldNotAnswer(callerContext context.Context, connection *Connection, cause error) bool {
    if nil != callerContext.Err() || true == deadlinePassed(callerContext) || (nil != connection && true == connection.isClosed()) {
        return false
    }

    return storefailure.CouldNotAnswer(cause)
}

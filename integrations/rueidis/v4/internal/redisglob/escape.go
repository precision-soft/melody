package redisglob

import (
    "strings"
)

/* Escape writes a literal prefix so a SCAN MATCH or KEYS pattern built on it matches that prefix alone */
func Escape(value string) string {
    var builder strings.Builder

    for index := 0; index < len(value); index++ {
        switch value[index] {
        case '*', '?', '[', ']', '\\':
            builder.WriteByte('\\')
        }

        builder.WriteByte(value[index])
    }

    return builder.String()
}

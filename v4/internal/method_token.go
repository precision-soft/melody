package internal

import "strings"

/* IsMethodToken answers whether a declared http method is one token, the only form a request can carry */
func IsMethodToken(method string) bool {
    if "" == method {
        return false
    }

    for index := 0; index < len(method); index++ {
        character := method[index]
        if ('a' <= character && 'z' >= character) || ('A' <= character && 'Z' >= character) || ('0' <= character && '9' >= character) {
            continue
        }

        if false == strings.ContainsRune("!#$%&'*+-.^_`|~", rune(character)) {
            return false
        }
    }

    return true
}

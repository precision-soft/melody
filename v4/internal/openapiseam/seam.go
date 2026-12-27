/* Package openapiseam is the door the application ends the openapi registry's wiring phase through, and reads what the registry finds for a boot warning; a Token is valid only when NewToken built it, which code outside v4 cannot call, and the door refuses any other. */
package openapiseam

import httpcontract "github.com/precision-soft/melody/v4/http/contract"

type Token struct {
    valid bool
}

func NewToken() Token {
    return Token{valid: true}
}

/* Valid answers whether NewToken built the token; the zero Token, the only one code outside v4 can make, is not. */
func (instance Token) Valid() bool {
    return instance.valid
}

type ServingMarker interface {
    MarkServing(token Token)
}

/* UnreadableStringOption is a field under the json string option written as "5" that refuses "5", with the first route that describes it */
type UnreadableStringOption struct {
    Route     string
    TypeName  string
    FieldName string
}

type UnreadableStringOptionFinder func(routeDefinitions []httpcontract.RouteDefinition, registry any) []UnreadableStringOption

var unreadableStringOptionFinder UnreadableStringOptionFinder

/* InstallUnreadableStringOptionFinder is called once, by the openapi package's init */
func InstallUnreadableStringOptionFinder(finder UnreadableStringOptionFinder) {
    unreadableStringOptionFinder = finder
}

/* UnreadableStringOptions answers the fields the documented types of the routes hold, none where the openapi package is not linked */
func UnreadableStringOptions(routeDefinitions []httpcontract.RouteDefinition, registry any) []UnreadableStringOption {
    if nil == unreadableStringOptionFinder {
        return nil
    }

    return unreadableStringOptionFinder(routeDefinitions, registry)
}

/* Package bootseam is the door the application's boot registers the framework's own listeners and judges the static configuration through; a Token is valid only when NewToken built it, which code outside v4 cannot call, and the door refuses any other. */
package bootseam

import (
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
)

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

/* MustBeValid panics naming the door when the token is not one NewToken built. */
func (instance Token) MustBeValid(door string) {
    if true == instance.valid {
        return
    }

    exception.Panic(
        exception.NewError(
            "the door is called by the framework's boot only",
            exceptioncontract.Context{
                "door": door,
            },
            nil,
        ),
    )
}

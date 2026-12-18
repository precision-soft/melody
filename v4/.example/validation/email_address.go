package validation

import (
    "net/mail"

    melodyvalidation "github.com/precision-soft/melody/v4/validation"
    melodyvalidationcontract "github.com/precision-soft/melody/v4/validation/contract"
)

/* EmailAddressMaximumBytes is the width of the account's email column */
const EmailAddressMaximumBytes = 254

/* EmailAddressRefusal answers why the value cannot be an account's address, empty when it can: present, within the column, of the framework's email shape as typed, so surrounding spaces are refused rather than trimmed, and a bare address the mailer's parser reads back unchanged, so the welcome mail is never refused after the account committed */
func EmailAddressRefusal(value string) string {
    if "" == value {
        return "email is required"
    }

    if EmailAddressMaximumBytes < len(value) {
        return "email must stay within 254 bytes"
    }

    if validationErr := (&melodyvalidation.Email{}).Validate(melodyvalidationcontract.ValidationContext{Field: "email"}, value); nil != validationErr {
        return "email is not a valid address"
    }

    if false == mailerReadsBackTheSameAddress(value) {
        return "email is not a valid address"
    }

    return ""
}

/* mailerReadsBackTheSameAddress answers whether the mailer's parser reads the value as itself, so a display name, angle brackets or a quoted local part, each read back as another address, are refused with what the parser refuses */
func mailerReadsBackTheSameAddress(value string) bool {
    parsed, parseErr := mail.ParseAddress(value)

    return nil == parseErr && value == parsed.Address
}

package validation

import (
    "strings"
    "testing"
)

func TestEmailAddressRefusal_AdmitsAnAddressOfTheEmailShapeWithinTheColumn(t *testing.T) {
    for _, value := range []string{"ada@example.test", "Ada.Lovelace+shop@Example.Test", strings.Repeat("a", 241) + "@example.test"} {
        if refusal := EmailAddressRefusal(value); "" != refusal {
            t.Fatalf("expected %q admitted, got %q", value, refusal)
        }
    }
}

func TestEmailAddressRefusal_RefusesABlankALongAndAMalformedAddressByName(t *testing.T) {
    for value, wanted := range map[string]string{
        "":                                             "email is required",
        strings.Repeat("a", 242) + "@example.test":     "email must stay within 254 bytes",
        "ada":                                          "email is not a valid address",
        " ada@example.test":                            "email is not a valid address",
        "ada@example.test\r\nBcc: eve@example.test":    "email is not a valid address",
        "<b>ada</b>@example.test":                      "email is not a valid address",
        "ada..lovelace@example.test":                   "email is not a valid address",
        ".ada@example.test":                            "email is not a valid address",
        "ada.@example.test":                            "email is not a valid address",
        "ada@example..test":                            "email is not a valid address",
        "<ada@example.test>":                           "email is not a valid address",
        "Ada <ada@example.test>":                       "email is not a valid address",
    } {
        if refusal := EmailAddressRefusal(value); wanted != refusal {
            t.Fatalf("expected %q refused with %q, got %q", value, wanted, refusal)
        }
    }
}

func TestMailerReadsBackTheSameAddress_RefusesWhatTheParserRefusesOrReadsAsAnotherAddress(t *testing.T) {
    for value, wanted := range map[string]bool{
        "ada@example.test":           true,
        "ada..lovelace@example.test": false,
        "Ada <ada@example.test>":     false,
        "<ada@example.test>":         false,
        "\"ada\"@example.test":       false,
    } {
        if got := mailerReadsBackTheSameAddress(value); wanted != got {
            t.Fatalf("expected %q read back as itself %t, got %t", value, wanted, got)
        }
    }
}

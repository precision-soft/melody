package internal

import (
    "slices"
    "strings"
    "testing"
)

func TestValidateTrustedProxyList_AcceptsPrefixesAddressesAndEmptyEntries(t *testing.T) {
    validationErr := ValidateTrustedProxyList([]string{"10.0.0.0/8", "::ffff:10.0.0.5", "192.168.1.1", "  ", ""})
    if nil != validationErr {
        t.Fatalf("expected the list to be accepted, got %v", validationErr)
    }
}

func TestValidateTrustedProxyList_RefusesAnEntryThatIsNeitherPrefixNorAddress(t *testing.T) {
    validationErr := ValidateTrustedProxyList([]string{"10.0.0.0/8", "10.0.0.0/33"})
    if nil == validationErr {
        t.Fatalf("expected the malformed prefix to be refused")
    }

    if false == strings.Contains(validationErr.Error(), "neither a CIDR prefix nor an address") {
        t.Fatalf("unexpected refusal: %v", validationErr)
    }
}

func TestValidateTrustedProxyList_OfNothingIsAccepted(t *testing.T) {
    if validationErr := ValidateTrustedProxyList(nil); nil != validationErr {
        t.Fatalf("expected an empty list to be accepted, got %v", validationErr)
    }
}

func TestTrustedProxyListOf_ReadsATextOrAStringListWithoutTheBlankEntries(t *testing.T) {
    for name, testCase := range map[string]struct {
        value    any
        expected []string
    }{
        "a comma-separated text":          {value: " 10.0.0.0/8, ,192.0.2.1 ,", expected: []string{"10.0.0.0/8", "192.0.2.1"}},
        "a blank text":                    {value: "  ", expected: []string{}},
        "a string list an override wrote": {value: []string{" ::1", "", "fd00::/8"}, expected: []string{"::1", "fd00::/8"}},
    } {
        trustedProxyList, isList := TrustedProxyListOf(testCase.value)
        if false == isList || false == slices.Equal(testCase.expected, trustedProxyList) {
            t.Fatalf("%s: expected %v, got %v (list %v)", name, testCase.expected, trustedProxyList, isList)
        }
    }
}

func TestTrustedProxyListOf_AnyOtherValueIsNotAList(t *testing.T) {
    for _, value := range []any{nil, 1, true, []any{"10.0.0.0/8"}} {
        if _, isList := TrustedProxyListOf(value); true == isList {
            t.Fatalf("%v: expected no list", value)
        }
    }
}

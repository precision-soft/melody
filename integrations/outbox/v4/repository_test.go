package outbox

import (
    "strings"
    "testing"
)

func TestNewRelay_RefusesAMalformedTransportName(t *testing.T) {
    for _, transportName := range []string{"-orders", "a b", strings.Repeat("a", 65), "orders/eu"} {
        expectPanicNamingField(t, "RelayConfig.TransportName", func() {
            NewRelay(&fakeRepository{}, &fakeTransport{}, &stringCodec{}, RelayConfig{TransportName: transportName})
        })
    }
}

func TestValidateTransportName_AdmitsEmptyAndTheNamesOfItsAlphabet(t *testing.T) {
    for _, transportName := range []string{"", "orders", "orders.eu-west_1:priority", strings.Repeat("a", 64)} {
        if validationErr := validateTransportName(transportName, "EnqueueOptions.Transport"); nil != validationErr {
            t.Fatalf("expected %q admitted, got %v", transportName, validationErr)
        }
    }

    expectErrorNamingField(t, validateTransportName("_orders", "EnqueueOptions.Transport"), "EnqueueOptions.Transport")
}

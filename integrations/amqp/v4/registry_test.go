package amqp

import (
    "fmt"
    "slices"
    "strings"
    "sync"
    "testing"
)

type registryProbeMessage struct {
    Id int
}

type registryOtherMessage struct {
    Id int
}

func TestMessageRegistry_RoundTripsANameToAFreshValueOfItsType(t *testing.T) {
    registry := NewMessageRegistry()
    RegisterMessage[registryProbeMessage](registry, "probe")

    name, exists := registry.NameFor(registryProbeMessage{Id: 1})
    if false == exists || "probe" != name {
        t.Fatalf("expected the registered name, got %q exists=%v", name, exists)
    }

    /* New answers a pointer: the decoder unmarshals into it, and a value would decode into a copy */
    message, built := registry.New("probe")
    if false == built {
        t.Fatal("expected the registered name to build a message")
    }

    typed, isTyped := message.(*registryProbeMessage)
    if false == isTyped {
        t.Fatalf("expected a pointer to the registered type, got %T", message)
    }

    if 0 != typed.Id {
        t.Fatalf("expected a zero value to decode into, got %+v", typed)
    }
}

func TestMessageRegistry_AnswersFalseForAnythingUnregistered(t *testing.T) {
    registry := NewMessageRegistry()
    RegisterMessage[registryProbeMessage](registry, "probe")

    if name, exists := registry.NameFor(registryOtherMessage{}); true == exists || "" != name {
        t.Fatalf("expected an unregistered type to have no name, got %q", name)
    }

    if message, built := registry.New("absent"); true == built || nil != message {
        t.Fatalf("expected an unregistered name to build nothing, got %v", message)
    }

    if name, exists := registry.NameFor(&registryProbeMessage{}); true == exists || "" != name {
        t.Fatalf("expected a pointer to be a different type, got %q", name)
    }
}

func TestRegisterMessage_AdmitsTheSamePairAndRefusesEitherCollision(t *testing.T) {
    registry := NewMessageRegistry()
    RegisterMessage[registryProbeMessage](registry, "probe")
    RegisterMessage[registryProbeMessage](registry, "probe")

    for _, probe := range []struct {
        name     string
        register func()
    }{
        {name: "name taken by another type", register: func() { RegisterMessage[registryOtherMessage](registry, "probe") }},
        {name: "type registered under another name", register: func() { RegisterMessage[registryProbeMessage](registry, "other") }},
    } {
        func() {
            defer func() {
                if nil == recover() {
                    t.Fatalf("%s: expected the collision to be refused", probe.name)
                }
            }()

            probe.register()
        }()
    }
}

func TestMessageRegistry_IsSafeUnderConcurrentRegistrationAndReads(t *testing.T) {
    registry := NewMessageRegistry()

    var waitGroup sync.WaitGroup
    waitGroup.Add(3)

    go func() {
        defer waitGroup.Done()

        RegisterMessage[registryProbeMessage](registry, "probe")
    }()

    go func() {
        defer waitGroup.Done()

        _, _ = registry.NameFor(registryProbeMessage{})
    }()

    go func() {
        defer waitGroup.Done()

        _, _ = registry.New("probe")
    }()

    waitGroup.Wait()

    if name, exists := registry.NameFor(registryProbeMessage{}); false == exists || "probe" != name {
        t.Fatalf("expected the registration to have landed, got %q exists=%v", name, exists)
    }
}

func TestRegisterMessage_RefusesANilRegistryAnEmptyNameAndAnInterfaceTypeNamingThem(t *testing.T) {
    for _, probe := range []struct {
        name     string
        message  string
        register func()
    }{
        {name: "nil registry", message: "amqp message registry is nil", register: func() { RegisterMessage[registryProbeMessage](nil, "probe") }},
        {name: "empty name", message: "amqp message name is empty", register: func() { RegisterMessage[registryProbeMessage](NewMessageRegistry(), "") }},
        {name: "interface type", message: "amqp message type is an interface", register: func() { RegisterMessage[fmt.Stringer](NewMessageRegistry(), "probe") }},
    } {
        func() {
            defer func() {
                recovered := recover()
                if nil == recovered || false == strings.Contains(fmt.Sprint(recovered), probe.message) {
                    t.Fatalf("%s: expected the refusal %q, got %v", probe.name, probe.message, recovered)
                }
            }()

            probe.register()
        }()
    }
}

func TestMessageRegistry_NamesAnswersASortedCopy(t *testing.T) {
    registry := NewMessageRegistry()
    if names := registry.Names(); nil == names || 0 != len(names) {
        t.Fatalf("expected an empty slice for an empty registry, got %#v", names)
    }

    RegisterMessage[registryProbeMessage](registry, "probe")
    RegisterMessage[int](registry, "count")
    RegisterMessage[registryProbeMessage](registry, "probe")

    names := registry.Names()
    if false == slices.Equal([]string{"count", "probe"}, names) {
        t.Fatalf("expected the names once each and sorted, got %q", names)
    }

    names[0] = "changed"
    if false == slices.Equal([]string{"count", "probe"}, registry.Names()) {
        t.Fatalf("expected the registry untouched by the caller's slice, got %q", registry.Names())
    }
}

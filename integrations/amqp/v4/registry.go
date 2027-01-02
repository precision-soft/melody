package amqp

import (
    "maps"
    "reflect"
    "slices"
    "sync"

    "github.com/precision-soft/melody/v4/exception"
)

func NewMessageRegistry() *MessageRegistry {
    return &MessageRegistry{
        typeByName: make(map[string]reflect.Type),
        nameByType: make(map[reflect.Type]string),
    }
}

type MessageRegistry struct {
    mutex      sync.RWMutex
    typeByName map[string]reflect.Type
    nameByType map[reflect.Type]string
}

/* RegisterMessage refuses a nil registry, an empty name and an interface type, which no dispatched message carries as its dynamic type and no decode can build */
func RegisterMessage[T any](registry *MessageRegistry, name string) {
    messageType := reflect.TypeOf((*T)(nil)).Elem()

    if nil == registry {
        exception.Panic(exception.NewError("amqp message registry is nil", map[string]any{"argument": "registry", "type": messageType.String()}, nil))
    }

    if "" == name {
        exception.Panic(exception.NewError("amqp message name is empty", map[string]any{"argument": "name", "type": messageType.String()}, nil))
    }

    if reflect.Interface == messageType.Kind() {
        exception.Panic(exception.NewError("amqp message type is an interface; register the concrete type the message is dispatched as", map[string]any{"name": name, "type": messageType.String()}, nil))
    }

    registry.mutex.Lock()
    defer registry.mutex.Unlock()

    if existingType, exists := registry.typeByName[name]; true == exists && existingType != messageType {
        exception.Panic(exception.NewError(
            "amqp message name is already registered to a different type",
            map[string]any{"name": name, "existingType": existingType.String(), "newType": messageType.String()},
            nil,
        ))
    }

    if existingName, exists := registry.nameByType[messageType]; true == exists && existingName != name {
        exception.Panic(exception.NewError(
            "amqp message type is already registered under a different name",
            map[string]any{"type": messageType.String(), "existingName": existingName, "newName": name},
            nil,
        ))
    }

    registry.typeByName[name] = messageType
    registry.nameByType[messageType] = name
}

func (instance *MessageRegistry) NameFor(message any) (string, bool) {
    instance.mutex.RLock()
    defer instance.mutex.RUnlock()

    name, exists := instance.nameByType[reflect.TypeOf(message)]
    return name, exists
}

func (instance *MessageRegistry) New(name string) (any, bool) {
    instance.mutex.RLock()
    messageType, exists := instance.typeByName[name]
    instance.mutex.RUnlock()

    if false == exists {
        return nil, false
    }

    return reflect.New(messageType).Interface(), true
}

/* Names answers the registered message names, sorted; an empty registry answers an empty slice, and the slice is the caller's. */
func (instance *MessageRegistry) Names() []string {
    instance.mutex.RLock()
    defer instance.mutex.RUnlock()

    names := slices.AppendSeq(make([]string, 0, len(instance.typeByName)), maps.Keys(instance.typeByName))
    slices.Sort(names)

    return names
}

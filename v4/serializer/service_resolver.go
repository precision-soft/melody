package serializer

import (
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    serializercontract "github.com/precision-soft/melody/v4/serializer/contract"
)

/* ServiceSerializer is the default json serializer, registered behind a Has gate so an application may register its own first; SerializerMustFromRuntime and SerializerFromRuntime answer it. ServiceSerializerManager is what content negotiation reads, so the serializer under ServiceSerializer reaches a response only on the result handler's fallback path; a media type is added by registering a manager built by NewSerializerManager with the wider map. */
const (
    ServiceSerializer        = "service.serializer"
    ServiceSerializerManager = "service.serializer.manager"
)

func SerializerManagerMustFromRuntime(runtimeInstance containercontract.Runtime) *SerializerManager {
    return runtime.MustFromRuntime[*SerializerManager](runtimeInstance, ServiceSerializerManager)
}

/* SerializerManagerFromRuntime answers the serializer manager, or the resolution's error when it cannot. */
func SerializerManagerFromRuntime(runtimeInstance containercontract.Runtime) (*SerializerManager, error) {
    return runtime.FromRuntime[*SerializerManager](runtimeInstance, ServiceSerializerManager)
}

func SerializerMustFromRuntime(runtimeInstance containercontract.Runtime) serializercontract.Serializer {
    return runtime.MustFromRuntime[serializercontract.Serializer](runtimeInstance, ServiceSerializer)
}

/* SerializerFromRuntime answers the request serializer, or the resolution's error when it cannot. */
func SerializerFromRuntime(runtimeInstance containercontract.Runtime) (serializercontract.Serializer, error) {
    return runtime.FromRuntime[serializercontract.Serializer](runtimeInstance, ServiceSerializer)
}

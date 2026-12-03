package config

import (
    "context"
    "slices"
    "testing"

    configcontract "github.com/precision-soft/melody/v4/config/contract"
    "github.com/precision-soft/melody/v4/exception"
    serializercontract "github.com/precision-soft/melody/v4/serializer/contract"
)

func newFormatVersionedConfiguration(t *testing.T, declared []serializercontract.FormatVersion) (*Configuration, error) {
    t.Helper()

    environment, environmentErr := NewEnvironment(context.Background(), &testEnvironmentSource{values: map[string]string{}})
    if nil != environmentErr {
        t.Fatalf("new environment error: %v", environmentErr)
    }

    return NewConfiguration(environment, "/tmp/melody", ConfigurationConfig{SupportedFormatVersions: declared})
}

func TestSupportedFormatVersions_TheDefaultIsTheCurrentVersionAndTheThirdMajor(t *testing.T) {
    configuration, configurationErr := newFormatVersionedConfiguration(t, nil)
    if nil != configurationErr {
        t.Fatalf("unexpected configuration error: %v", configurationErr)
    }

    expected := []serializercontract.FormatVersion{serializercontract.FormatVersion4, serializercontract.FormatVersion3}
    if supported := configuration.Kernel().SupportedFormatVersions(); false == slices.Equal(expected, supported) {
        t.Fatalf("expected %v, got %v", expected, supported)
    }
}

func TestSupportedFormatVersions_TheDeclaredVersionsKeepTheCurrentOne(t *testing.T) {
    configuration, configurationErr := newFormatVersionedConfiguration(t, []serializercontract.FormatVersion{serializercontract.FormatVersion4})
    if nil != configurationErr {
        t.Fatalf("unexpected configuration error: %v", configurationErr)
    }

    supported := configuration.Kernel().SupportedFormatVersions()
    if false == slices.Equal([]serializercontract.FormatVersion{serializercontract.FormatVersion4}, supported) {
        t.Fatalf("expected the current version alone, got %v", supported)
    }

    supported[0] = serializercontract.FormatVersion3
    if serializercontract.FormatVersion4 != configuration.Kernel().SupportedFormatVersions()[0] {
        t.Fatalf("expected the answer to be a copy the caller cannot write through")
    }
}

func TestSupportedFormatVersions_AVersionWithoutATranslatorOrDeclaredTwiceRefusesNamingTheField(t *testing.T) {
    for _, declared := range [][]serializercontract.FormatVersion{{2}, {5}, {3, 3}, {4, 4}} {
        _, configurationErr := newFormatVersionedConfiguration(t, declared)
        if nil == configurationErr || "ApplicationConfig.SupportedFormatVersions" != exception.FromError(configurationErr).Context()["field"] {
            t.Fatalf("expected %v refused naming the field, got %v", declared, configurationErr)
        }
    }
}

type formatVersionAnsweringKernel struct {
    configcontract.KernelConfiguration
    supported []serializercontract.FormatVersion
}

func (instance *formatVersionAnsweringKernel) SupportedFormatVersions() []serializercontract.FormatVersion {
    return instance.supported
}

func TestSupportedFormatVersionsFromRuntime_AnswersTheConfigurationsVersionsElseTheDefault(t *testing.T) {
    declared, declaredErr := newFormatVersionedConfiguration(t, []serializercontract.FormatVersion{serializercontract.FormatVersion4})
    if nil != declaredErr {
        t.Fatalf("unexpected configuration error: %v", declaredErr)
    }

    var typedNilKernel *formatVersionAnsweringKernel
    defaults := []serializercontract.FormatVersion{serializercontract.FormatVersion4, serializercontract.FormatVersion3}

    for _, testCase := range []struct {
        name          string
        configuration configcontract.Configuration
        expected      []serializercontract.FormatVersion
    }{
        {name: "the configuration's versions", configuration: declared, expected: []serializercontract.FormatVersion{serializercontract.FormatVersion4}},
        {name: "no configuration", configuration: nil, expected: defaults},
        {name: "a kernel configuration that is a typed nil", configuration: kernelAnsweringConfiguration{kernel: typedNilKernel}, expected: defaults},
        {name: "a kernel configuration that is nil", configuration: kernelAnsweringConfiguration{}, expected: defaults},
    } {
        t.Run(testCase.name, func(t *testing.T) {
            if supported := SupportedFormatVersionsFromRuntime(runtimeOverConfiguration(t, testCase.configuration)); false == slices.Equal(testCase.expected, supported) {
                t.Fatalf("expected %v, got %v", testCase.expected, supported)
            }
        })
    }

    realRuntime := runtimeOverConfiguration(t, nil)
    foreignRuntime := foreignScopeRuntime{Runtime: realRuntime, scope: typedNilConfigurationScope{Scope: realRuntime.Scope()}}
    if supported := SupportedFormatVersionsFromRuntime(foreignRuntime); false == slices.Equal(defaults, supported) {
        t.Fatalf("expected the default for a typed-nil configuration, got %v", supported)
    }
}

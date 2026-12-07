package awss3

import (
    "reflect"
    "context"
    "io"
    nethttp "net/http"
    "net/http/httptest"
    "strings"
    "sync/atomic"
    "testing"
    "time"

    "github.com/minio/minio-go/v7"

    applicationcontract "github.com/precision-soft/melody/v4/application/contract"
    "github.com/precision-soft/melody/v4/bound"
    melodyconfig "github.com/precision-soft/melody/v4/config"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    melodystorage "github.com/precision-soft/melody/v4/storage"
    storagecontract "github.com/precision-soft/melody/v4/storage/contract"
)

type spyServiceRegistrar struct {
    names []string
}

func (instance *spyServiceRegistrar) Environment() string {
    return melodyconfig.EnvironmentDevelopment
}

func (instance *spyServiceRegistrar) RegisterService(serviceName string, provider any, options containercontract.RegisterOptions) {
    instance.names = append(instance.names, serviceName)
}

func (instance *spyServiceRegistrar) Register(serviceName string, provider any, options containercontract.RegisterOptions) error {
    instance.RegisterService(serviceName, provider, options)

    return nil
}

func (instance *spyServiceRegistrar) MustRegister(serviceName string, provider any, options containercontract.RegisterOptions) {
    instance.RegisterService(serviceName, provider, options)
}

type spyBootWarningRegistrar struct {
    declared map[string]struct{}
    warnings []applicationcontract.BootWarning
}

func (instance *spyBootWarningRegistrar) DeclareBootWarning(name string, config applicationcontract.BootWarningConfig) {
    if nil == instance.declared {
        instance.declared = make(map[string]struct{})
    }

    instance.declared[name] = struct{}{}
}

func (instance *spyBootWarningRegistrar) AddBootWarning(warning applicationcontract.BootWarning) {
    instance.warnings = append(instance.warnings, warning)
}

func TestModule_RegisterBootWarningsDeclaresTheCodeAndAddsTheWarningForAPlaintextEndpointOffThisMachine(t *testing.T) {
    for _, testCase := range []struct {
        name     string
        client   *minio.Client
        expected int
    }{
        {"no client", nil, 0},
        {"plaintext off this machine", newClientFor(t, "s3.example.com", false), 1},
        {"plaintext on a loopback address", newClientFor(t, "127.0.0.1:9000", false), 0},
        {"https", newClientFor(t, "s3.example.com", true), 0},
    } {
        forgetJudgedPlaintextEndpoints(t)

        registrar := &spyBootWarningRegistrar{}
        NewModule(ModuleConfig{Client: testCase.client, Bucket: "bucket"}).RegisterBootWarnings(registrar)

        if _, declared := registrar.declared[PlaintextEndpointBootWarningName]; false == declared || 1 != len(registrar.declared) {
            t.Fatalf("%s: expected the code declared, got %v", testCase.name, registrar.declared)
        }

        if testCase.expected != len(registrar.warnings) {
            t.Fatalf("%s: expected %d warnings, got %v", testCase.name, testCase.expected, registrar.warnings)
        }

        if 1 == testCase.expected {
            warning := registrar.warnings[0]
            if PlaintextEndpointBootWarningName != warning.Name || "s3.example.com" != warning.Context["endpoint"] || 1 != len(warning.Context) || plaintextEndpointWarningMessage != warning.Message {
                t.Fatalf("%s: expected the warning naming the endpoint alone, got %v", testCase.name, warning)
            }
        }
    }

    forgetJudgedPlaintextEndpoints(t)

    client := newClientFor(t, "s3.example.com", false)
    NewModule(ModuleConfig{Client: client, Bucket: "bucket"}).RegisterBootWarnings(&spyBootWarningRegistrar{})

    registrar := &spyBootWarningRegistrar{}
    NewModule(ModuleConfig{Client: client, Bucket: "other"}).RegisterBootWarnings(registrar)
    if 0 != len(registrar.warnings) {
        t.Fatalf("expected an endpoint already named to add nothing, got %v", registrar.warnings)
    }
}

func TestModule_NameAndDescription(t *testing.T) {
    module := NewModule(ModuleConfig{})

    if "aws.s3" != module.Name() {
        t.Fatalf("Name() = %q, want %q", module.Name(), "aws.s3")
    }

    if "aws.s3.plaintextEndpoint" != PlaintextEndpointBootWarningName {
        t.Fatalf("PlaintextEndpointBootWarningName = %q, want %q", PlaintextEndpointBootWarningName, "aws.s3.plaintextEndpoint")
    }

    if "" == module.Description() {
        t.Fatal("Description() must not be empty")
    }
}

func TestModule_RegisterServices(t *testing.T) {
    registrar := &spyServiceRegistrar{}
    NewModule(ModuleConfig{}).RegisterServices(registrar)
    if 0 != len(registrar.names) {
        t.Fatalf("expected no service without a client, got %v", registrar.names)
    }

    registrar = &spyServiceRegistrar{}
    NewModule(ModuleConfig{Client: &minio.Client{}, Bucket: "bucket"}).RegisterServices(registrar)
    if 1 != len(registrar.names) || melodystorage.ServiceStorage != registrar.names[0] {
        t.Fatalf("expected the storage service, got %v", registrar.names)
    }
}

func TestModule_TheStorageConfigReachesTheRegistration(t *testing.T) {
    defer func() {
        if nil == recover() {
            t.Fatal("expected the module's refused storage config to fail the registration")
        }
    }()

    NewModule(ModuleConfig{Client: &minio.Client{}, Bucket: "bucket", Storage: StorageConfig{PutSpoolLimit: bound.UnlimitedCount()}}).RegisterServices(&spyServiceRegistrar{})
}

func TestModule_ABucketOrAStorageWithNoClientIsRefusedNamingIt(t *testing.T) {
    for field, config := range map[string]ModuleConfig{
        "ModuleConfig.Bucket":  {Bucket: "documents"},
        "ModuleConfig.Storage": {Storage: StorageConfig{PutSpoolLimit: bound.Of(1024)}},
    } {
        func() {
            defer func() {
                recoveredErr, isError := recover().(error)
                if false == isError || field != exception.LogContext(recoveredErr, exception.LogContextOptions{})["field"] {
                    t.Fatalf("expected a refusal naming %s, got %v", field, recoveredErr)
                }
            }()

            NewModule(config).RegisterServices(&spyServiceRegistrar{})
        }()
    }
}

func (instance *spyServiceRegistrar) ReservePhaseService(serviceName string, kind containercontract.Kind) error {
    return nil
}

func (instance *spyServiceRegistrar) ReservePhaseServiceType(serviceName string, serviceType reflect.Type) error {
    return nil
}

type containerServiceRegistrar struct {
    containercontract.Container
}

func (instance containerServiceRegistrar) Environment() string {
    return melodyconfig.EnvironmentDevelopment
}

func (instance containerServiceRegistrar) RegisterService(serviceName string, provider any, options containercontract.RegisterOptions) {
    instance.Container.MustRegister(serviceName, provider, options)
}

func resolveStorageWithin(t *testing.T, serviceContainer containercontract.Container, budget time.Duration) error {
    t.Helper()

    runContext, cancel := context.WithTimeout(t.Context(), budget)
    defer cancel()

    _, resolveErr := runtime.FromRuntime[storagecontract.Storage](runtime.NewRun(runContext, serviceContainer.NewScope()), melodystorage.ServiceStorage)

    return resolveErr
}

func TestModule_ABucketCheckEnsuresTheBucketBeforeAnsweringTheStorageAndIsBuiltAtBootWithItsMode(t *testing.T) {
    for _, mode := range []containercontract.BootFailureMode{containercontract.BootFailureWarns, containercontract.BootFailureFailsBoot} {
        serviceContainer := container.NewContainer(container.ContainerConfig{})
        NewModule(ModuleConfig{
            Client:      newClientFor(t, "127.0.0.1:1", false),
            Bucket:      "bucket",
            BucketCheck: BucketCheckConfig{Enabled: true, Region: "us-east-1", BootFailure: mode},
        }).RegisterServices(containerServiceRegistrar{Container: serviceContainer})

        registrations := serviceContainer.(interface {
            BuiltAtBootRegistrations() []containercontract.BuiltAtBootRegistration
        }).BuiltAtBootRegistrations()
        if 1 != len(registrations) || melodystorage.ServiceStorage != registrations[0].ServiceName || mode != registrations[0].BootFailure {
            t.Fatalf("%s: expected the storage built at boot with the declared mode, got %v", mode, registrations)
        }

        resolveErr := resolveStorageWithin(t, serviceContainer, 2*time.Second)
        if nil == resolveErr || false == strings.Contains(strings.Join(exception.BuildCauseChain(resolveErr, 16), " | "), "object storage bucket check failed") {
            t.Fatalf("%s: expected the storage refused over the bucket check, got %v", mode, resolveErr)
        }
    }
}

func TestModule_WithoutABucketCheckTheStorageCallsNoS3AtBuild(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    NewModule(ModuleConfig{Client: newClientFor(t, "127.0.0.1:1", false), Bucket: "bucket"}).RegisterServices(containerServiceRegistrar{Container: serviceContainer})

    if 0 != len(serviceContainer.(interface {
        BuiltAtBootRegistrations() []containercontract.BuiltAtBootRegistration
    }).BuiltAtBootRegistrations()) {
        t.Fatalf("expected the storage not built at boot")
    }

    if resolveErr := resolveStorageWithin(t, serviceContainer, 2*time.Second); nil != resolveErr {
        t.Fatalf("expected the storage built without reaching S3, got %v", resolveErr)
    }
}

func TestModule_ABucketCheckWithoutAClientOrNotEnabledIsRefused(t *testing.T) {
    for _, testCase := range []struct {
        name     string
        config   ModuleConfig
        expected string
    }{
        {"no client", ModuleConfig{BucketCheck: BucketCheckConfig{Enabled: true}}, "the aws.s3 module is handed a bucket check and has no client"},
        {"a region not enabled", ModuleConfig{Client: newClientFor(t, "127.0.0.1:1", false), Bucket: "bucket", BucketCheck: BucketCheckConfig{Region: "us-east-1"}}, "the aws.s3 module's bucket check is configured and not enabled"},
        {"a mode not enabled", ModuleConfig{Client: newClientFor(t, "127.0.0.1:1", false), Bucket: "bucket", BucketCheck: BucketCheckConfig{BootFailure: containercontract.BootFailureFailsBoot}}, "the aws.s3 module's bucket check is configured and not enabled"},
    } {
        func() {
            defer func() {
                recovered := recover()
                refusal, isRefusal := recovered.(*exception.Error)
                if false == isRefusal || testCase.expected != refusal.Message() {
                    t.Fatalf("%s: expected %q, got %v", testCase.name, testCase.expected, recovered)
                }
            }()

            NewModule(testCase.config).RegisterServices(containerServiceRegistrar{Container: container.NewContainer(container.ContainerConfig{})})
        }()
    }
}

func TestModule_ABucketCheckCreatesAMissingBucketInItsRegion(t *testing.T) {
    var createBody atomic.Value
    server := httptest.NewServer(nethttp.HandlerFunc(func(writer nethttp.ResponseWriter, request *nethttp.Request) {
        if nethttp.MethodPut == request.Method {
            body, _ := io.ReadAll(request.Body)
            createBody.Store(string(body))
            writer.WriteHeader(nethttp.StatusOK)

            return
        }

        writer.WriteHeader(nethttp.StatusNotFound)
    }))
    t.Cleanup(server.Close)

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    NewModule(ModuleConfig{
        Client:      newClientFor(t, strings.TrimPrefix(server.URL, "http://"), false),
        Bucket:      "bucket",
        BucketCheck: BucketCheckConfig{Enabled: true, Region: "eu-central-1"},
    }).RegisterServices(containerServiceRegistrar{Container: serviceContainer})

    if resolveErr := resolveStorageWithin(t, serviceContainer, 5*time.Second); nil != resolveErr {
        t.Fatalf("expected the storage answered after the bucket was created, got %v", resolveErr)
    }

    body, _ := createBody.Load().(string)
    if false == strings.Contains(body, "eu-central-1") {
        t.Fatalf("expected the bucket created in the declared region, got %q", body)
    }
}

func TestModule_NameIsTheExportedModuleName(t *testing.T) {
    if "aws.s3" != ModuleName || ModuleName != (&Module{}).Name() {
        t.Fatalf("expected the module named by ModuleName, got %q", (&Module{}).Name())
    }
}

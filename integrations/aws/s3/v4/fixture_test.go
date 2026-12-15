package awss3

import (
    "context"
    "testing"

    "github.com/minio/minio-go/v7"
    "github.com/minio/minio-go/v7/pkg/credentials"
    applicationcontract "github.com/precision-soft/melody/v4/application/contract"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
)

func bucketTestRuntime() containercontract.Runtime {
    return runtime.NewRun(context.Background(), container.NewContainer(container.ContainerConfig{}).NewScope())
}

/* the judged hosts live for the process, so each test starts from none */
func forgetJudgedPlaintextEndpoints(t *testing.T) {
    t.Helper()

    processPlaintextEndpointJudge.judged.Clear()
    t.Cleanup(processPlaintextEndpointJudge.judged.Clear)
}

func newClientFor(t *testing.T, endpoint string, secure bool) *Client {
    t.Helper()

    client, clientErr := minio.New(endpoint, &minio.Options{Creds: credentials.NewStaticV4("access", "secret", ""), Secure: secure, Region: "us-east-1"})
    if nil != clientErr {
        t.Fatalf("client for %q: %v", endpoint, clientErr)
    }

    return &Client{raw: client}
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

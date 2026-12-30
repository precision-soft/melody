//go:build !melody_env_embedded

package application

import (
    "context"
    "testing"
    "testing/fstest"

    "github.com/precision-soft/melody/v4/internal"
    "github.com/precision-soft/melody/v4/internal/testhelper"
)

func TestNewApplication_EnvironmentFilesABinaryDoesNotEmbedAreNamedInABootWarning(t *testing.T) {
    ignored := NewApplication(context.Background(), ApplicationConfig{EnvironmentFiles: fstest.MapFS{".env": &fstest.MapFile{Data: []byte("MELODY_ENV=prod\n")}}, PublicFiles: testhelper.NewEmbeddedStaticFs()})
    if 1 != len(ignored.bootWarnings) || internal.BootWarningNameEnvironmentFilesIgnored != ignored.bootWarnings[0].Name || "ApplicationConfig.EnvironmentFiles" != ignored.bootWarnings[0].Context["field"] {
        t.Fatalf("expected the ignored files named, got %+v", ignored.bootWarnings)
    }

    var typedNil fstest.MapFS
    for _, config := range []ApplicationConfig{{PublicFiles: testhelper.NewEmbeddedStaticFs()}, {EnvironmentFiles: typedNil, PublicFiles: testhelper.NewEmbeddedStaticFs()}} {
        if warnings := NewApplication(context.Background(), config).bootWarnings; 0 != len(warnings) {
            t.Fatalf("expected no warning where no files are given, got %+v", warnings)
        }
    }
}

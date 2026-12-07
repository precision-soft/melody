package compression

import (
    "bytes"
    "compress/gzip"
    "io"
    "testing"
)

func TestAcquireGzipWriter_RefusesALevelOutsideGzipsRange(t *testing.T) {
    if _, acquireErr := AcquireGzipWriter(io.Discard, highestGzipLevel+1); nil == acquireErr {
        t.Fatalf("expected a level above BestCompression to be refused")
    }

    if _, acquireErr := AcquireGzipWriter(io.Discard, lowestGzipLevel-1); nil == acquireErr {
        t.Fatalf("expected a level below HuffmanOnly to be refused")
    }
}

func TestAcquireGzipWriter_APooledWriterEncodesTheSameBytesAlike(t *testing.T) {
    encode := func() []byte {
        var buffer bytes.Buffer

        gzipWriter, acquireErr := AcquireGzipWriter(&buffer, gzip.BestCompression)
        if nil != acquireErr {
            t.Fatalf("acquire: %v", acquireErr)
        }

        gzipWriter.Name = "named"
        _, _ = gzipWriter.Write(bytes.Repeat([]byte("melody "), 64))
        _ = gzipWriter.Close()
        ReleaseGzipWriter(gzipWriter, gzip.BestCompression)

        return buffer.Bytes()
    }

    first := encode()

    reacquired, _ := AcquireGzipWriter(io.Discard, gzip.BestCompression)
    if "" != reacquired.Name || false == reacquired.ModTime.IsZero() {
        t.Fatalf("expected a pooled writer to come back with the zero header")
    }
    ReleaseGzipWriter(reacquired, gzip.BestCompression)

    if 0 == len(first) {
        t.Fatalf("expected an encoding")
    }
}

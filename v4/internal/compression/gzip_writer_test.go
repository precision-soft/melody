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

        _, _ = gzipWriter.Write(bytes.Repeat([]byte("melody "), 64))
        _ = gzipWriter.Close()
        ReleaseGzipWriter(gzipWriter, gzip.BestCompression)

        return buffer.Bytes()
    }

    first := encode()
    if second := encode(); 0 == len(first) || false == bytes.Equal(first, second) {
        t.Fatalf("expected two encodings of the same bytes alike")
    }

    /* the race detector drops a quarter of the puts on purpose, so a hundred attempts all missing means the release stopped pooling */
    for attempt := 0; attempt < 100; attempt++ {
        named, _ := AcquireGzipWriter(io.Discard, gzip.BestCompression)
        named.Name = "named"
        _ = named.Close()
        ReleaseGzipWriter(named, gzip.BestCompression)

        reacquired, _ := AcquireGzipWriter(io.Discard, gzip.BestCompression)
        if reacquired != named {
            ReleaseGzipWriter(reacquired, gzip.BestCompression)

            continue
        }

        if "" != reacquired.Name || false == reacquired.ModTime.IsZero() {
            t.Fatalf("expected a pooled writer to come back with the zero header")
        }
        ReleaseGzipWriter(reacquired, gzip.BestCompression)

        return
    }

    t.Fatalf("expected the pool to hand a released writer back within 100 attempts")
}

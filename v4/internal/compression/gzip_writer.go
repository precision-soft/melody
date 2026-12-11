package compression

import (
    "compress/gzip"
    "io"
    "sync"
)

/* the pools are indexed by compression level, since a writer keeps the level it was built with; an invalid level fails at creation. */
const lowestGzipLevel = gzip.HuffmanOnly
const highestGzipLevel = gzip.BestCompression

var gzipWriterPools [highestGzipLevel - lowestGzipLevel + 1]sync.Pool

func gzipWriterPoolFor(level int) *sync.Pool {
    if lowestGzipLevel > level || highestGzipLevel < level {
        return nil
    }

    return &gzipWriterPools[level-lowestGzipLevel]
}

/* AcquireGzipWriter hands out a pooled writer reset onto destination, since a fresh one allocates its whole deflate state. Its header is the zero one, no name and modification time 0, so the same bytes at the same level encode alike. */
func AcquireGzipWriter(destination io.Writer, level int) (*gzip.Writer, error) {
    pool := gzipWriterPoolFor(level)
    if nil == pool {
        return gzip.NewWriterLevel(destination, level)
    }

    pooled, isWriter := pool.Get().(*gzip.Writer)
    if false == isWriter {
        return gzip.NewWriterLevel(destination, level)
    }

    pooled.Reset(destination)

    return pooled, nil
}

/* ReleaseGzipWriter is called only once Close has returned; Reset clears a failed Close's error, so the writer stays reusable. */
func ReleaseGzipWriter(gzipWriter *gzip.Writer, level int) {
    pool := gzipWriterPoolFor(level)
    if nil == pool {
        return
    }

    pool.Put(gzipWriter)
}

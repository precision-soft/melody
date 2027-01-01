package static

import (
    "crypto/rand"
    "encoding/hex"
    "io"
    nethttp "net/http"
    "strconv"
    "strings"
    "sync"
)

/* byteRange is a span of a representation, its length at least 1 */
type byteRange struct {
    start  int64
    length int64
}

func (instance byteRange) end() int64 {
    return instance.start + instance.length
}

type rangeOutcome int

const (
    rangeAbsent rangeOutcome = iota
    rangeIgnored
    rangeUnsatisfiable
    rangeSatisfiable
)

const (
    rangeIgnoredRepeatedHeader = "the Range header is repeated"
    rangeIgnoredMalformed      = "the Range header is not a byte range set"
    rangeIgnoredOtherUnit      = "the Range unit is not bytes"
    rangeIgnoredEmptyFile      = "the file is empty"
    rangeIgnoredPastMaxRanges  = "the Range header names more ranges than RangeConfig.MaxRanges"
)

/* sets naming more than maxRanges ranges are counted before merging */
func parseRangeHeader(lines []string, size int64, maxRanges int) ([]byteRange, rangeOutcome, string) {
    if 0 == len(lines) {
        return nil, rangeAbsent, ""
    }

    if 1 < len(lines) {
        return nil, rangeIgnored, rangeIgnoredRepeatedHeader
    }

    unit, rangeSet, found := strings.Cut(lines[0], "=")
    if false == found {
        return nil, rangeIgnored, rangeIgnoredMalformed
    }

    if false == strings.EqualFold("bytes", strings.TrimSpace(unit)) {
        return nil, rangeIgnored, rangeIgnoredOtherUnit
    }

    if 0 == size {
        return nil, rangeIgnored, rangeIgnoredEmptyFile
    }

    ranges := make([]byteRange, 0, 4)
    rangeCount := 0

    /* lazily, so a header of commas past MaxRanges stops without slicing every element */
    for rawElement := range strings.SplitSeq(rangeSet, ",") {
        element := strings.TrimSpace(rawElement)
        if "" == element {
            continue
        }

        rangeCount = rangeCount + 1
        if maxRanges < rangeCount {
            return nil, rangeIgnored, rangeIgnoredPastMaxRanges
        }

        firstText, lastText, hasDash := strings.Cut(element, "-")
        if false == hasDash {
            return nil, rangeIgnored, rangeIgnoredMalformed
        }

        firstText = strings.TrimSpace(firstText)
        lastText = strings.TrimSpace(lastText)

        if "" == firstText {
            suffixLength, valid := parseRangePosition(lastText)
            if false == valid {
                return nil, rangeIgnored, rangeIgnoredMalformed
            }

            if 0 == suffixLength {
                continue
            }

            if suffixLength > size {
                suffixLength = size
            }

            ranges = append(ranges, byteRange{start: size - suffixLength, length: suffixLength})

            continue
        }

        first, firstValid := parseRangePosition(firstText)
        if false == firstValid {
            return nil, rangeIgnored, rangeIgnoredMalformed
        }

        last := size - 1
        if "" != lastText {
            parsedLast, lastValid := parseRangePosition(lastText)
            if false == lastValid || first > parsedLast {
                return nil, rangeIgnored, rangeIgnoredMalformed
            }

            if parsedLast < last {
                last = parsedLast
            }
        }

        if first >= size {
            continue
        }

        ranges = append(ranges, byteRange{start: first, length: last - first + 1})
    }

    if 0 == rangeCount {
        return nil, rangeIgnored, rangeIgnoredMalformed
    }

    if 0 == len(ranges) {
        return nil, rangeUnsatisfiable, ""
    }

    return ranges, rangeSatisfiable, ""
}

/* parseRangePosition admits digits alone, so a sign, a space inside or an overflow is malformed */
func parseRangePosition(text string) (int64, bool) {
    if "" == text {
        return 0, false
    }

    for index := 0; index < len(text); index = index + 1 {
        if '0' > text[index] || '9' < text[index] {
            return 0, false
        }
    }

    value, parseErr := strconv.ParseInt(text, 10, 64)
    if nil != parseErr {
        return 0, false
    }

    return value, true
}

/* repeated until no two are left, since one merge can bridge two kept ranges */
func coalesceRanges(ranges []byteRange, gap int64) []byteRange {
    merged := make([]byteRange, 0, len(ranges))

    for _, candidate := range ranges {
        merged = append(merged, candidate)
        mergedIndex := len(merged) - 1

        for {
            neighbourIndex := -1
            for index := range merged {
                if index != mergedIndex && true == rangesWithinGap(merged[index], merged[mergedIndex], gap) {
                    neighbourIndex = index

                    break
                }
            }

            if -1 == neighbourIndex {
                break
            }

            keptIndex := min(neighbourIndex, mergedIndex)
            removedIndex := max(neighbourIndex, mergedIndex)

            start := min(merged[keptIndex].start, merged[removedIndex].start)
            end := max(merged[keptIndex].end(), merged[removedIndex].end())
            merged[keptIndex] = byteRange{start: start, length: end - start}

            merged = append(merged[:removedIndex], merged[removedIndex+1:]...)
            mergedIndex = keptIndex
        }
    }

    return merged
}

func rangesWithinGap(first byteRange, second byteRange, gap int64) bool {
    return second.start <= first.end()+gap && first.start <= second.end()+gap
}

func ifRangeAdmits(headerValue string, entityTag string, lastModified string) bool {
    validator := strings.TrimSpace(headerValue)
    if "" == validator {
        return true
    }

    if true == strings.HasPrefix(validator, "\"") || true == strings.HasPrefix(validator, "W/") {
        if true == strings.HasPrefix(validator, "W/") || "" == entityTag || true == strings.HasPrefix(entityTag, "W/") {
            return false
        }

        return validator == entityTag
    }

    if "" == lastModified {
        return false
    }

    validatorTime, validatorErr := nethttp.ParseTime(validator)
    if nil != validatorErr {
        return false
    }

    lastModifiedTime, lastModifiedErr := nethttp.ParseTime(lastModified)
    if nil != lastModifiedErr {
        return false
    }

    return true == validatorTime.Equal(lastModifiedTime)
}

/* maxConsecutiveEmptyReads bounds a source answering (0, nil), which would otherwise spin a goroutine forever */
const maxConsecutiveEmptyReads = 100

/* progressBoundedReader hands the reader's bytes on and answers io.ErrNoProgress after maxConsecutiveEmptyReads (0, nil) reads in a row */
type progressBoundedReader struct {
    reader     io.Reader
    emptyReads int
}

func (instance *progressBoundedReader) Read(buffer []byte) (int, error) {
    readCount, readErr := instance.reader.Read(buffer)
    if 0 < readCount || nil != readErr || 0 == len(buffer) {
        instance.emptyReads = 0
        return readCount, readErr
    }

    instance.emptyReads = instance.emptyReads + 1
    if maxConsecutiveEmptyReads <= instance.emptyReads {
        return 0, io.ErrNoProgress
    }

    return 0, nil
}

type progressBoundedFile struct {
    progressBoundedReader
    closer io.Closer
}

func newProgressBoundedFile(file io.ReadCloser) *progressBoundedFile {
    return &progressBoundedFile{progressBoundedReader: progressBoundedReader{reader: file}, closer: file}
}

func (instance *progressBoundedFile) Close() error {
    return instance.closer.Close()
}

/* rangeSegment is one span of the source, preceded by the bytes framing it */
type rangeSegment struct {
    preamble []byte
    start    int64
    length   int64
}

/* rangeBody reads its segments off a seekable source, each after its preamble, then the trailer; the source is closed once. */
type rangeBody struct {
    source   io.ReadSeeker
    closer   io.Closer
    segments []rangeSegment
    trailer  []byte

    segmentIndex   int
    preambleOffset int
    trailerOffset  int
    positioned     bool
    remaining      int64
    emptyReads     int

    closeOnce sync.Once
    closeErr  error
}

func (instance *rangeBody) Read(buffer []byte) (int, error) {
    if 0 == len(buffer) {
        return 0, nil
    }

    for instance.segmentIndex < len(instance.segments) {
        segment := instance.segments[instance.segmentIndex]

        if instance.preambleOffset < len(segment.preamble) {
            copied := copy(buffer, segment.preamble[instance.preambleOffset:])
            instance.preambleOffset = instance.preambleOffset + copied

            return copied, nil
        }

        if false == instance.positioned {
            if _, seekErr := instance.source.Seek(segment.start, io.SeekStart); nil != seekErr {
                return 0, seekErr
            }

            instance.positioned = true
            instance.remaining = segment.length
        }

        if 0 < instance.remaining {
            window := buffer
            if int64(len(window)) > instance.remaining {
                window = window[:instance.remaining]
            }

            readCount, readErr := instance.source.Read(window)
            instance.remaining = instance.remaining - int64(readCount)

            if nil != readErr && io.EOF != readErr {
                return readCount, readErr
            }

            if io.EOF == readErr && 0 < instance.remaining && 0 == readCount {
                return 0, io.ErrUnexpectedEOF
            }

            if 0 < readCount {
                instance.emptyReads = 0
                return readCount, nil
            }

            instance.emptyReads = instance.emptyReads + 1
            if maxConsecutiveEmptyReads <= instance.emptyReads {
                return 0, io.ErrNoProgress
            }

            continue
        }

        instance.segmentIndex = instance.segmentIndex + 1
        instance.preambleOffset = 0
        instance.positioned = false
    }

    if instance.trailerOffset < len(instance.trailer) {
        copied := copy(buffer, instance.trailer[instance.trailerOffset:])
        instance.trailerOffset = instance.trailerOffset + copied

        return copied, nil
    }

    return 0, io.EOF
}

func (instance *rangeBody) Close() error {
    instance.closeOnce.Do(func() {
        instance.closeErr = instance.closer.Close()
    })

    return instance.closeErr
}

/* length is the bytes the body reads, the Content-Length it is sent under */
func (instance *rangeBody) length() int64 {
    total := int64(len(instance.trailer))
    for _, segment := range instance.segments {
        total = total + int64(len(segment.preamble)) + segment.length
    }

    return total
}

func newSingleRangeBody(source io.ReadSeeker, closer io.Closer, span byteRange) *rangeBody {
    return &rangeBody{
        source:   source,
        closer:   closer,
        segments: []rangeSegment{{start: span.start, length: span.length}},
    }
}

/* newMultipartRangeBody frames each range as a multipart/byteranges part carrying the representation's type and its Content-Range */
func newMultipartRangeBody(source io.ReadSeeker, closer io.Closer, ranges []byteRange, size int64, contentType string, boundary string) *rangeBody {
    segments := make([]rangeSegment, 0, len(ranges))

    for index, span := range ranges {
        preamble := ""
        if 0 < index {
            preamble = "\r\n"
        }

        preamble = preamble + "--" + boundary + "\r\nContent-Type: " + contentType + "\r\nContent-Range: " + formatContentRange(span, size) + "\r\n\r\n"

        segments = append(segments, rangeSegment{preamble: []byte(preamble), start: span.start, length: span.length})
    }

    return &rangeBody{
        source:   source,
        closer:   closer,
        segments: segments,
        trailer:  []byte("\r\n--" + boundary + "--\r\n"),
    }
}

func formatContentRange(span byteRange, size int64) string {
    return "bytes " + strconv.FormatInt(span.start, 10) + "-" + strconv.FormatInt(span.end()-1, 10) + "/" + strconv.FormatInt(size, 10)
}

func formatUnsatisfiedContentRange(size int64) string {
    return "bytes */" + strconv.FormatInt(size, 10)
}

/* newMultipartBoundary is 30 random bytes in hex, which no part's bytes are expected to hold */
func newMultipartBoundary() (string, error) {
    randomBytes := make([]byte, 30)
    if _, readErr := rand.Read(randomBytes); nil != readErr {
        return "", readErr
    }

    return hex.EncodeToString(randomBytes), nil
}

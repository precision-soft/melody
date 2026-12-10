package static

import (
    "bytes"
    "encoding/hex"
    "errors"
    "io"
    "mime"
    "mime/multipart"
    nethttp "net/http"
    goruntime "runtime"
    "strings"
    "testing"
    "testing/fstest"
)

func TestParseRangeHeader_ReadsTheThreeForms(t *testing.T) {
    cases := []struct {
        header   string
        expected []byteRange
    }{
        {"bytes=2-5", []byteRange{{start: 2, length: 4}}},
        {"bytes=7-", []byteRange{{start: 7, length: 3}}},
        {"bytes=-3", []byteRange{{start: 7, length: 3}}},
        {"bytes=8-99", []byteRange{{start: 8, length: 2}}},
        {"bytes=-50", []byteRange{{start: 0, length: 10}}},
        {"bytes= 0-0 , ,9-9", []byteRange{{start: 0, length: 1}, {start: 9, length: 1}}},
    }

    for _, testCase := range cases {
        ranges, outcome, _ := parseRangeHeader([]string{testCase.header}, 10, 64)
        if rangeSatisfiable != outcome {
            t.Fatalf("%q: expected satisfiable, got %v", testCase.header, outcome)
        }

        if len(testCase.expected) != len(ranges) {
            t.Fatalf("%q: expected %v, got %v", testCase.header, testCase.expected, ranges)
        }

        for index := range ranges {
            if testCase.expected[index] != ranges[index] {
                t.Fatalf("%q: expected %v, got %v", testCase.header, testCase.expected, ranges)
            }
        }
    }
}

func TestParseRangeHeader_IgnoresWhatIsNotAByteRangeSet(t *testing.T) {
    cases := []struct {
        name  string
        lines []string
        size  int64
    }{
        {"other unit", []string{"items=0-1"}, 10},
        {"no equals sign", []string{"bytes 0-1"}, 10},
        {"non digits", []string{"bytes=a-1"}, 10},
        {"a sign", []string{"bytes=+1-2"}, 10},
        {"no dash", []string{"bytes=5"}, 10},
        {"overflow", []string{"bytes=0-99999999999999999999"}, 10},
        {"first past last", []string{"bytes=5-2"}, 10},
        {"empty set", []string{"bytes="}, 10},
        {"only commas", []string{"bytes=,,"}, 10},
        {"a malformed member beside a good one", []string{"bytes=0-1,x"}, 10},
        {"two header lines", []string{"bytes=0-1", "bytes=2-3"}, 10},
        {"zero-length file", []string{"bytes=0-1"}, 0},
    }

    for _, testCase := range cases {
        if _, outcome, reason := parseRangeHeader(testCase.lines, testCase.size, 64); rangeIgnored != outcome || "" == reason {
            t.Fatalf("%s: expected ignored with a reason, got %v %q", testCase.name, outcome, reason)
        }
    }

    if _, outcome, _ := parseRangeHeader(nil, 10, 64); rangeAbsent != outcome {
        t.Fatalf("expected no Range line to be absent, got %v", outcome)
    }
}

func TestParseRangeHeader_ReadsTheUnitWithoutCase(t *testing.T) {
    for _, header := range []string{"BYTES=0-1", "Bytes=0-1", " bytes =0-1"} {
        if _, outcome, _ := parseRangeHeader([]string{header}, 10, 64); rangeSatisfiable != outcome {
            t.Fatalf("%q: expected satisfiable, got %v", header, outcome)
        }
    }
}

func TestParseRangeHeader_AnswersUnsatisfiableWhenNoRangeReachesTheFile(t *testing.T) {
    for _, header := range []string{"bytes=10-", "bytes=-0", "bytes=10-20,15-,-0"} {
        if _, outcome, _ := parseRangeHeader([]string{header}, 10, 64); rangeUnsatisfiable != outcome {
            t.Fatalf("%q: expected unsatisfiable, got %v", header, outcome)
        }
    }

    ranges, outcome, _ := parseRangeHeader([]string{"bytes=10-20,0-1"}, 10, 64)
    if rangeSatisfiable != outcome || 1 != len(ranges) || (byteRange{start: 0, length: 2}) != ranges[0] {
        t.Fatalf("expected the range past the end dropped and the other kept, got %v %v", outcome, ranges)
    }
}

func TestParseRangeHeader_IgnoresASetPastMaxRanges(t *testing.T) {
    set := func(count int) string {
        members := make([]string, 0, count)
        for index := 0; index < count; index = index + 1 {
            members = append(members, "0-0")
        }

        return "bytes=" + strings.Join(members, ",")
    }

    if _, outcome, _ := parseRangeHeader([]string{set(4)}, 10, 4); rangeSatisfiable != outcome {
        t.Fatalf("expected a set at the cap to pass, got %v", outcome)
    }

    if _, outcome, reason := parseRangeHeader([]string{set(5)}, 10, 4); rangeIgnored != outcome || rangeIgnoredPastMaxRanges != reason {
        t.Fatalf("expected a set past the cap, counted before merging, ignored, got %v %q", outcome, reason)
    }
}

func TestCoalesceRanges_MergesOverlappingAdjacentAndNearRanges(t *testing.T) {
    cases := []struct {
        name     string
        ranges   []byteRange
        gap      int64
        expected []byteRange
    }{
        {"overlapping", []byteRange{{0, 5}, {3, 5}}, 0, []byteRange{{0, 8}}},
        {"adjacent", []byteRange{{0, 5}, {5, 5}}, 0, []byteRange{{0, 10}}},
        {"apart past a zero gap", []byteRange{{0, 5}, {6, 4}}, 0, []byteRange{{0, 5}, {6, 4}}},
        {"a gap equal to the setting", []byteRange{{0, 10}, {138, 2}}, 128, []byteRange{{0, 140}}},
        {"a gap one past the setting", []byteRange{{0, 10}, {139, 2}}, 128, []byteRange{{0, 10}, {139, 2}}},
        {"a bridge", []byteRange{{0, 2}, {10, 2}, {2, 8}}, 0, []byteRange{{0, 12}}},
        {"a contained range", []byteRange{{0, 10}, {2, 2}}, 0, []byteRange{{0, 10}}},
    }

    for _, testCase := range cases {
        merged := coalesceRanges(testCase.ranges, testCase.gap)
        if len(testCase.expected) != len(merged) {
            t.Fatalf("%s: expected %v, got %v", testCase.name, testCase.expected, merged)
        }

        for index := range merged {
            if testCase.expected[index] != merged[index] {
                t.Fatalf("%s: expected %v, got %v", testCase.name, testCase.expected, merged)
            }
        }
    }
}

func TestCoalesceRanges_KeepsTheOrderOfFirstAppearance(t *testing.T) {
    merged := coalesceRanges([]byteRange{{50, 5}, {0, 5}, {20, 5}, {52, 10}}, 0)

    expected := []byteRange{{50, 12}, {0, 5}, {20, 5}}
    if len(expected) != len(merged) {
        t.Fatalf("expected %v, got %v", expected, merged)
    }

    for index := range merged {
        if expected[index] != merged[index] {
            t.Fatalf("expected %v, got %v", expected, merged)
        }
    }
}

func TestCoalesceRanges_NeverAnswersMoreThanTheFile(t *testing.T) {
    members := make([]string, 0, 64)
    for index := 0; index < 64; index = index + 1 {
        members = append(members, "0-")
    }

    ranges, outcome, _ := parseRangeHeader([]string{"bytes=" + strings.Join(members, ",")}, 1000, 64)
    if rangeSatisfiable != outcome {
        t.Fatalf("expected satisfiable, got %v", outcome)
    }

    merged := coalesceRanges(ranges, 0)
    if 1 != len(merged) || 1000 != merged[0].length {
        t.Fatalf("expected one range of the whole file, got %v", merged)
    }
}

func TestIfRangeAdmits_ComparesTagsStrongly(t *testing.T) {
    if false == ifRangeAdmits("", `"a"`, "") {
        t.Fatalf("expected an absent header to admit")
    }

    if false == ifRangeAdmits(`"a"`, `"a"`, "") {
        t.Fatalf("expected an equal strong tag to admit")
    }

    for _, testCase := range []struct {
        header string
        tag    string
    }{
        {`W/"a"`, `"a"`},
        {`W/"a"`, `W/"a"`},
        {`"a"`, `W/"a"`},
        {`"b"`, `"a"`},
        {`"a"`, ""},
    } {
        if true == ifRangeAdmits(testCase.header, testCase.tag, "Mon, 07 Dec 2026 10:00:00 GMT") {
            t.Fatalf("expected %q against %q refused", testCase.header, testCase.tag)
        }
    }
}

func TestIfRangeAdmits_ComparesADateExactly(t *testing.T) {
    lastModified := "Mon, 07 Dec 2026 10:00:00 GMT"

    if false == ifRangeAdmits(lastModified, `"a"`, lastModified) {
        t.Fatalf("expected the equal date to admit")
    }

    if false == ifRangeAdmits("Monday, 07-Dec-26 10:00:00 GMT", `"a"`, lastModified) {
        t.Fatalf("expected the equal date in another format to admit")
    }

    for _, header := range []string{"Mon, 07 Dec 2026 10:00:01 GMT", "Mon, 07 Dec 2026 09:59:59 GMT", "yesterday"} {
        if true == ifRangeAdmits(header, `"a"`, lastModified) {
            t.Fatalf("expected %q refused", header)
        }
    }

    if true == ifRangeAdmits(lastModified, `"a"`, "") {
        t.Fatalf("expected a date refused when no Last-Modified was sent")
    }
}

type closeCountingReadSeeker struct {
    *bytes.Reader
    closes int
}

func (instance *closeCountingReadSeeker) Close() error {
    instance.closes = instance.closes + 1

    return nil
}

func TestRangeBody_FramesEachPartAndStatesItsLength(t *testing.T) {
    content := []byte("0123456789abcdefghij")
    source := &closeCountingReadSeeker{Reader: bytes.NewReader(content)}
    ranges := []byteRange{{start: 15, length: 3}, {start: 0, length: 2}, {start: 5, length: 5}}

    body := newMultipartRangeBody(source, source, ranges, int64(len(content)), "text/plain; charset=utf-8", "boundary0123")

    payload, readErr := io.ReadAll(body)
    if nil != readErr {
        t.Fatalf("read: %v", readErr)
    }

    if false == bytes.HasPrefix(payload, []byte("--boundary0123\r\n")) {
        t.Fatalf("expected the body to open on the first delimiter, got %q", payload[:20])
    }

    if int64(len(payload)) != body.length() {
        t.Fatalf("expected the stated length %d, read %d", body.length(), len(payload))
    }

    reader := multipart.NewReader(bytes.NewReader(payload), "boundary0123")
    for index, span := range ranges {
        part, partErr := reader.NextPart()
        if nil != partErr {
            t.Fatalf("part %d: %v", index, partErr)
        }

        if "text/plain; charset=utf-8" != part.Header.Get("Content-Type") {
            t.Fatalf("part %d: unexpected type %q", index, part.Header.Get("Content-Type"))
        }

        if formatContentRange(span, int64(len(content))) != part.Header.Get("Content-Range") {
            t.Fatalf("part %d: unexpected range %q", index, part.Header.Get("Content-Range"))
        }

        partBytes, _ := io.ReadAll(part)
        if string(content[span.start:span.end()]) != string(partBytes) {
            t.Fatalf("part %d: expected %q, got %q", index, content[span.start:span.end()], partBytes)
        }
    }

    if _, nextErr := reader.NextPart(); io.EOF != nextErr {
        t.Fatalf("expected the closing delimiter after the last part, got %v", nextErr)
    }

    if "bytes 15-17/20" != formatContentRange(ranges[0], 20) {
        t.Fatalf("unexpected content range %q", formatContentRange(ranges[0], 20))
    }

    if _, _, parseErr := mime.ParseMediaType("multipart/byteranges; boundary=boundary0123"); nil != parseErr {
        t.Fatalf("parse: %v", parseErr)
    }
}

func TestRangeBody_ClosesTheFileOnce(t *testing.T) {
    source := &closeCountingReadSeeker{Reader: bytes.NewReader([]byte("0123456789"))}
    body := newSingleRangeBody(source, source, byteRange{start: 2, length: 3})

    payload, _ := io.ReadAll(body)
    if "234" != string(payload) || 3 != body.length() {
        t.Fatalf("expected the slice and its length, got %q %d", payload, body.length())
    }

    _ = body.Close()
    _ = body.Close()

    if 1 != source.closes {
        t.Fatalf("expected one close, got %d", source.closes)
    }
}

func TestRangeBody_AShortFileIsAnUnexpectedEnd(t *testing.T) {
    source := &closeCountingReadSeeker{Reader: bytes.NewReader([]byte("0123"))}
    body := newSingleRangeBody(source, source, byteRange{start: 2, length: 5})

    _, readErr := io.ReadAll(body)
    if false == errors.Is(readErr, io.ErrUnexpectedEOF) {
        t.Fatalf("expected an unexpected end, got %v", readErr)
    }
}

func TestNewMultipartBoundary_IsSixtyHexCharacters(t *testing.T) {
    first, firstErr := newMultipartBoundary()
    second, _ := newMultipartBoundary()

    if nil != firstErr || 60 != len(first) || first == second {
        t.Fatalf("expected two distinct 60-character boundaries, got %q %q %v", first, second, firstErr)
    }

    if _, decodeErr := hex.DecodeString(first); nil != decodeErr || strings.ToLower(first) != first {
        t.Fatalf("expected lower-case hex over all 60 characters, got %q", first)
    }
}

func TestFormatUnsatisfiedContentRange_NamesOnlyTheSize(t *testing.T) {
    if "bytes */10" != formatUnsatisfiedContentRange(10) {
        t.Fatalf("unexpected unsatisfied range %q", formatUnsatisfiedContentRange(10))
    }
}

func TestParseRangeHeader_ACommaFloodStopsAtMaxRangesWithoutSlicingEveryElement(t *testing.T) {
    header := "bytes=0-1" + strings.Repeat(",0-1", 8000)

    parseRangeHeader([]string{header}, 10, 2)

    before := goruntime.MemStats{}
    goruntime.ReadMemStats(&before)
    for range 50 {
        if _, outcome, _ := parseRangeHeader([]string{header}, 10, 2); rangeIgnored != outcome {
            t.Fatalf("expected the flood ignored past MaxRanges")
        }
    }
    after := goruntime.MemStats{}
    goruntime.ReadMemStats(&after)

    if allocated := after.TotalAlloc - before.TotalAlloc; allocated > 1024*1024 {
        t.Fatalf("expected the parse to stop before slicing every element, %d bytes allocated over 50 parses", allocated)
    }
}

func TestFileServer_ARangeOverASourceThatMakesNoProgressAnswersErrNoProgress(t *testing.T) {
    server := NewFileServer(Config{
        Mode:       ModeEmbedded,
        FileSystem: stallingFileSystem{FS: fstest.MapFS{"data.txt": &fstest.MapFile{Data: []byte("0123456789")}}},
    })

    for _, rangeHeader := range []string{"bytes=0-3", "bytes=0-1,5-6"} {
        statusCode, _, body, _ := serveReaderTestOpen(t, server, nethttp.MethodGet, "/data.txt", "Range", rangeHeader)
        if nethttp.StatusPartialContent != statusCode {
            t.Fatalf("%s: expected 206, got %d", rangeHeader, statusCode)
        }

        if readErr := readStallingBody(t, body); false == errors.Is(readErr, io.ErrNoProgress) {
            t.Fatalf("%s: expected io.ErrNoProgress, got %v", rangeHeader, readErr)
        }

        _ = body.Close()
    }
}

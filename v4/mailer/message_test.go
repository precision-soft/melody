package mailer

import (
    "net/mail"
    "bufio"
    "bytes"
    "encoding/base64"
    "io"
    "mime"
    "mime/multipart"
    "net/textproto"
    "regexp"
    "strings"
    "testing"
    "unicode/utf8"

    mailercontract "github.com/precision-soft/melody/v4/mailer/contract"
)

func TestRenderMessage_MultipartAlternative(t *testing.T) {
    payload, renderErr := RenderMessage(mailercontract.Message{
        From:    mailercontract.Address{Name: "Shop", Email: "shop@example.com"},
        To:      []mailercontract.Address{{Email: "ada@example.com"}},
        Subject: "Welcome",
        Text:    "Hello in plain text",
        Html:    "<p>Hello in html</p>",
        Headers: map[string]string{"X-Campaign": "welcome"},
    })
    if nil != renderErr {
        t.Fatalf("render: %v", renderErr)
    }

    rendered := string(payload)

    for _, expected := range []string{
        "From: \"Shop\" <shop@example.com>",
        "To: ada@example.com",
        "Subject: Welcome",
        "X-Campaign: welcome",
        "Content-Type: multipart/alternative;",
        "text/plain; charset=utf-8",
        "text/html; charset=utf-8",
        "Hello in plain text",
        "<p>Hello in html</p>",
    } {
        if false == strings.Contains(rendered, expected) {
            t.Fatalf("rendered message missing %q\n---\n%s", expected, rendered)
        }
    }
}

func TestRenderMessage_StripsHeaderInjection(t *testing.T) {
    payload, renderErr := RenderMessage(mailercontract.Message{
        From:    mailercontract.Address{Name: "Shop\r\nX-Injected: 1", Email: "shop@example.com"},
        To:      []mailercontract.Address{{Email: "ada@example.com"}},
        Subject: "Hello\r\nBcc: victim@example.com",
        Text:    "body",
    })
    if nil != renderErr {
        t.Fatalf("render: %v", renderErr)
    }

    rendered := string(payload)

    if true == strings.Contains(rendered, "\nBcc:") {
        t.Fatalf("subject header injection produced a new header line:\n%s", rendered)
    }

    if true == strings.Contains(rendered, "\nX-Injected") {
        t.Fatalf("address name header injection produced a new header line:\n%s", rendered)
    }
}

func TestRenderMessage_EncodesNonAsciiSubjectAndName(t *testing.T) {
    payload, renderErr := RenderMessage(mailercontract.Message{
        From:    mailercontract.Address{Name: "Ștefan Mureșan", Email: "stefan@example.com"},
        To:      []mailercontract.Address{{Email: "ada@example.com"}},
        Subject: "Comandă confirmată",
        Text:    "body",
    })
    if nil != renderErr {
        t.Fatalf("render: %v", renderErr)
    }

    rendered := string(payload)

    if true == strings.Contains(rendered, "Comandă confirmată") {
        t.Fatalf("subject was emitted as raw 8-bit text:\n%s", rendered)
    }

    expectedSubject := "Subject: " + mime.QEncoding.Encode("utf-8", "Comandă confirmată")
    if false == strings.Contains(rendered, expectedSubject) {
        t.Fatalf("expected an encoded-word subject %q in:\n%s", expectedSubject, rendered)
    }

    if true == strings.Contains(rendered, "\"Ștefan Mureșan\"") {
        t.Fatalf("display name was emitted as a raw quoted string:\n%s", rendered)
    }
    if false == strings.Contains(rendered, mime.QEncoding.Encode("utf-8", "Ștefan Mureșan")+" <stefan@example.com>") {
        t.Fatalf("expected an encoded-word display name in:\n%s", rendered)
    }
}

func TestRenderMessage_LongAsciiSubjectStaysUnderHardLineLimit(t *testing.T) {
    original := strings.Repeat("A", 2000)

    payload, renderErr := RenderMessage(mailercontract.Message{
        From:    mailercontract.Address{Email: "from@example.com"},
        To:      []mailercontract.Address{{Email: "to@example.com"}},
        Subject: original,
        Text:    "body",
    })
    if nil != renderErr {
        t.Fatalf("render: %v", renderErr)
    }

    for _, line := range strings.Split(string(payload), "\r\n") {
        if 998 < len(line) {
            t.Fatalf("header line exceeds the 998-octet hard limit: %d octets", len(line))
        }
    }

    header, parseErr := textproto.NewReader(bufio.NewReader(bytes.NewReader(payload))).ReadMIMEHeader()
    if nil != parseErr {
        t.Fatalf("parse headers: %v", parseErr)
    }

    decoded, decodeErr := new(mime.WordDecoder).DecodeHeader(header.Get("Subject"))
    if nil != decodeErr {
        t.Fatalf("decode subject: %v", decodeErr)
    }

    if decoded != original {
        t.Fatalf("subject did not round-trip through encoded-word chunking: got %d chars", len(decoded))
    }
}

func TestRenderMessage_EncodesNonAsciiAttachmentFilename(t *testing.T) {
    payload, renderErr := RenderMessage(mailercontract.Message{
        From: mailercontract.Address{Email: "shop@example.com"},
        To:   []mailercontract.Address{{Email: "ada@example.com"}},
        Text: "see attached",
        Attachments: []mailercontract.Attachment{
            {Filename: "factură.pdf", ContentType: "application/pdf", Content: []byte("pdf")},
        },
    })
    if nil != renderErr {
        t.Fatalf("render: %v", renderErr)
    }

    rendered := string(payload)

    if false == strings.Contains(rendered, "filename*=UTF-8''factur%C4%83.pdf") {
        t.Fatalf("expected an RFC 2231 extended filename in:\n%s", rendered)
    }
}

func TestRenderMessage_AttachmentFilenameTrailingBackslashDoesNotEscapeClosingQuote(t *testing.T) {
    payload, renderErr := RenderMessage(mailercontract.Message{
        From: mailercontract.Address{Email: "shop@example.com"},
        To:   []mailercontract.Address{{Email: "ada@example.com"}},
        Text: "see attached",
        Attachments: []mailercontract.Attachment{
            {Filename: `report\`, ContentType: "application/pdf", Content: []byte("pdf")},
        },
    })
    if nil != renderErr {
        t.Fatalf("render: %v", renderErr)
    }

    rendered := string(payload)

    if true == strings.Contains(rendered, `filename="report\"`) {
        t.Fatalf("a trailing backslash escaped the closing quote of the Content-Disposition filename, leaving an unterminated quoted-string:\n%s", rendered)
    }

    if false == strings.Contains(rendered, `filename="report"`) {
        t.Fatalf("expected the backslash to be stripped from the filename (matching the display-name sanitizer), got:\n%s", rendered)
    }
}

func TestRenderMessage_StructuredIdentifierHeadersAreNotEncoded(t *testing.T) {
    longMessageId := "<" + strings.Repeat("a", 70) + "@example.com>"

    payload, renderErr := RenderMessage(mailercontract.Message{
        From:    mailercontract.Address{Email: "shop@example.com"},
        To:      []mailercontract.Address{{Email: "ada@example.com"}},
        Subject: "Hello",
        Text:    "body",
        Headers: map[string]string{
            "In-Reply-To": longMessageId,
            "References":  longMessageId,
        },
    })
    if nil != renderErr {
        t.Fatalf("render: %v", renderErr)
    }

    rendered := string(payload)

    if true == strings.Contains(rendered, "=?utf-8?q?") {
        t.Fatalf("a structured identifier header must not be RFC 2047 encoded (it would break mail threading):\n%s", rendered)
    }

    if false == strings.Contains(rendered, longMessageId) {
        t.Fatalf("expected the In-Reply-To/References message-id to be emitted intact:\n%s", rendered)
    }
}

func TestRenderMessage_RejectsOverlongStructuredIdentifierHeader(t *testing.T) {
    overlongMessageId := "<" + strings.Repeat("a", 1000) + "@example.com>"

    _, renderErr := RenderMessage(mailercontract.Message{
        From:    mailercontract.Address{Email: "shop@example.com"},
        To:      []mailercontract.Address{{Email: "ada@example.com"}},
        Subject: "Hello",
        Text:    "body",
        Headers: map[string]string{
            "In-Reply-To": overlongMessageId,
        },
    })
    if nil == renderErr {
        t.Fatalf("expected an error for an overlong structured-identifier header, got nil")
    }

    if false == strings.Contains(renderErr.Error(), "In-Reply-To") {
        t.Fatalf("expected the error to name the offending header, got: %v", renderErr)
    }
}

func TestRenderMessage_RejectsControlCharacterInStructuredIdentifierHeader(t *testing.T) {
    _, renderErr := RenderMessage(mailercontract.Message{
        From:    mailercontract.Address{Email: "shop@example.com"},
        To:      []mailercontract.Address{{Email: "ada@example.com"}},
        Subject: "Hello",
        Text:    "body",
        Headers: map[string]string{
            "In-Reply-To": "<a\tb\x00c@example.com>",
        },
    })
    if nil == renderErr {
        t.Fatalf("expected an error for a control character in a structured-identifier header, got nil")
    }

    if false == strings.Contains(renderErr.Error(), "In-Reply-To") {
        t.Fatalf("expected the error to name the offending header, got: %v", renderErr)
    }
}

func TestRenderMessage_RejectsANonAsciiRuneOrAnInvalidByteInStructuredIdentifierHeader(t *testing.T) {
    for _, value := range []string{"<café@example.com>", "<a\xffb@example.com>"} {
        _, renderErr := RenderMessage(mailercontract.Message{
            From:    mailercontract.Address{Email: "shop@example.com"},
            To:      []mailercontract.Address{{Email: "ada@example.com"}},
            Subject: "Hello",
            Text:    "body",
            Headers: map[string]string{
                "References": value,
            },
        })
        if nil == renderErr || false == strings.Contains(renderErr.Error(), "outside printable ascii") {
            t.Fatalf("expected %q refused naming printable ascii, got: %v", value, renderErr)
        }
    }
}

func TestRenderMessage_AcceptsMultiTokenStructuredIdentifierHeaderWithinLimit(t *testing.T) {
    first := "<" + strings.Repeat("a", 600) + "@example.com>"
    second := "<" + strings.Repeat("b", 600) + "@example.com>"

    payload, renderErr := RenderMessage(mailercontract.Message{
        From:    mailercontract.Address{Email: "shop@example.com"},
        To:      []mailercontract.Address{{Email: "ada@example.com"}},
        Subject: "Hello",
        Text:    "body",
        Headers: map[string]string{
            "References": first + " " + second,
        },
    })
    if nil != renderErr {
        t.Fatalf("render: %v", renderErr)
    }

    rendered := string(payload)

    if false == strings.Contains(rendered, first) || false == strings.Contains(rendered, second) {
        t.Fatalf("expected both References tokens to be emitted intact:\n%s", rendered)
    }

    for _, line := range strings.Split(rendered, "\r\n") {
        if maxHardHeaderLineLength < len(line) {
            t.Fatalf("rendered References line exceeds the RFC 5322 limit: %d", len(line))
        }
    }
}

func TestRenderMessage_RefusesAReservedCallerHeader(t *testing.T) {
    for _, header := range []string{"Subject", "content-type", " From "} {
        payload, renderErr := RenderMessage(mailercontract.Message{
            From:    mailercontract.Address{Email: "shop@example.com"},
            To:      []mailercontract.Address{{Email: "ada@example.com"}},
            Subject: "Hello",
            Text:    "body",
            Headers: map[string]string{header: "Spoofed", "X-Campaign": "welcome"},
        })
        if nil == renderErr || false == strings.Contains(renderErr.Error(), "cannot be set in Headers") {
            t.Fatalf("%q: expected the reserved header refused, got %v:\n%s", header, renderErr, payload)
        }
    }
}

func TestRenderMessage_WritesTheCustomHeadersInTheOrderOfTheirNamesAndRefusesTwoSpellingsOfOne(t *testing.T) {
    message := mailercontract.Message{
        From:    mailercontract.Address{Email: "shop@example.com"},
        To:      []mailercontract.Address{{Email: "ada@example.com"}},
        Subject: "Hello",
        Text:    "body",
        Headers: map[string]string{"X-Zeta": "z", "X-Alpha": "a", "X-Mu": "m", "X-Beta": "b", "X-Kappa": "k"},
    }

    payload, renderErr := RenderMessage(message)
    if nil != renderErr {
        t.Fatalf("render: %v", renderErr)
    }

    rendered := string(payload)
    previous := -1
    for _, line := range []string{"X-Alpha: a", "X-Beta: b", "X-Kappa: k", "X-Mu: m", "X-Zeta: z"} {
        position := strings.Index(rendered, line)
        if position <= previous {
            t.Fatalf("expected %q after the header before it:\n%s", line, rendered)
        }
        previous = position
    }

    message.Headers = map[string]string{"X-Campaign": "a", "x-campaign": "b"}
    if _, renderErr := RenderMessage(message); nil == renderErr || false == strings.Contains(renderErr.Error(), "two spellings") {
        t.Fatalf("expected two spellings of one header refused, got %v", renderErr)
    }
}

func TestRenderMessage_RefusesAnAddressThatIsNotABareAddrSpec(t *testing.T) {
    for name, message := range map[string]mailercontract.Message{
        "from": {From: mailercontract.Address{Email: "a@b.c>, <x@y.z"}, To: []mailercontract.Address{{Email: "ada@example.com"}}},
        "to":   {From: mailercontract.Address{Email: "shop@example.com"}, To: []mailercontract.Address{{Email: "a@b.c>, <x@y.z"}}},
        "cc":   {From: mailercontract.Address{Email: "shop@example.com"}, Cc: []mailercontract.Address{{Email: "a@b.c>, <x@y.z"}}},
    } {
        if payload, renderErr := RenderMessage(message); nil == renderErr || true == strings.Contains(string(payload), "x@y.z") {
            t.Fatalf("%s: expected the injected address refused, got %v:\n%s", name, renderErr, payload)
        }
    }
}

func TestRenderMessage_AttachmentIsBase64InMixed(t *testing.T) {
    content := []byte("attachment-bytes")

    payload, renderErr := RenderMessage(mailercontract.Message{
        From:    mailercontract.Address{Email: "shop@example.com"},
        To:      []mailercontract.Address{{Email: "ada@example.com"}},
        Subject: "With file",
        Text:    "see attached",
        Attachments: []mailercontract.Attachment{
            {Filename: "report\".txt", ContentType: "text/plain", Content: content},
        },
    })
    if nil != renderErr {
        t.Fatalf("render: %v", renderErr)
    }

    rendered := string(payload)

    for _, expected := range []string{
        "Content-Type: multipart/mixed;",
        "Content-Transfer-Encoding: base64",
        "Content-Disposition: attachment; filename=\"report.txt\"",
        base64.StdEncoding.EncodeToString(content),
    } {
        if false == strings.Contains(rendered, expected) {
            t.Fatalf("rendered message missing %q\n---\n%s", expected, rendered)
        }
    }
}

func TestRenderMessage_InlineImageUsesMultipartRelatedWithContentId(t *testing.T) {
    logo := []byte("png-bytes")

    payload, renderErr := RenderMessage(mailercontract.Message{
        From:    mailercontract.Address{Email: "shop@example.com"},
        To:      []mailercontract.Address{{Email: "ada@example.com"}},
        Subject: "Branded",
        Html:    "<img src=\"cid:logo\">",
        Attachments: []mailercontract.Attachment{
            {Filename: "logo.png", ContentType: "image/png", Content: logo, ContentId: "logo"},
        },
    })
    if nil != renderErr {
        t.Fatalf("render: %v", renderErr)
    }

    rendered := string(payload)

    for _, expected := range []string{
        "Content-Type: multipart/related; type=\"text/html\";",
        "Content-ID: <logo>",
        "Content-Disposition: inline",
        "Content-Type: image/png",
        base64.StdEncoding.EncodeToString(logo),
    } {
        if false == strings.Contains(rendered, expected) {
            t.Fatalf("rendered message missing %q\n---\n%s", expected, rendered)
        }
    }

    if true == strings.Contains(rendered, "multipart/mixed") {
        t.Fatalf("an inline-only message must not be wrapped in multipart/mixed\n---\n%s", rendered)
    }

    if true == strings.Contains(rendered, "Content-Disposition: attachment") {
        t.Fatalf("an inline attachment must not use Content-Disposition: attachment\n---\n%s", rendered)
    }
}

func TestRenderMessage_InlineAttachmentCarriesFilenameOnDisposition(t *testing.T) {
    payload, renderErr := RenderMessage(mailercontract.Message{
        From:    mailercontract.Address{Email: "shop@example.com"},
        To:      []mailercontract.Address{{Email: "ada@example.com"}},
        Subject: "Branded",
        Html:    "<img src=\"cid:logo\">",
        Attachments: []mailercontract.Attachment{
            {Filename: "logo.png", ContentType: "image/png", Content: []byte("png"), ContentId: "logo"},
        },
    })
    if nil != renderErr {
        t.Fatalf("render: %v", renderErr)
    }

    rendered := string(payload)

    if false == strings.Contains(rendered, "Content-Disposition: inline; filename=\"logo.png\"") {
        t.Fatalf("expected the inline attachment to carry its filename on the disposition\n---\n%s", rendered)
    }

    if false == strings.Contains(rendered, "Content-ID: <logo>") {
        t.Fatalf("expected the inline attachment to keep its Content-ID\n---\n%s", rendered)
    }

    if true == strings.Contains(rendered, "Content-Disposition: attachment") {
        t.Fatalf("an inline attachment must not use Content-Disposition: attachment\n---\n%s", rendered)
    }
}

func TestRenderMessage_InlineAttachmentWithoutFilenameKeepsBareInlineDisposition(t *testing.T) {
    payload, renderErr := RenderMessage(mailercontract.Message{
        From:    mailercontract.Address{Email: "shop@example.com"},
        To:      []mailercontract.Address{{Email: "ada@example.com"}},
        Subject: "Branded",
        Html:    "<img src=\"cid:logo\">",
        Attachments: []mailercontract.Attachment{
            {ContentType: "image/png", Content: []byte("png"), ContentId: "logo"},
        },
    })
    if nil != renderErr {
        t.Fatalf("render: %v", renderErr)
    }

    rendered := string(payload)

    if false == strings.Contains(rendered, "Content-Disposition: inline"+lineBreak) {
        t.Fatalf("expected a bare inline disposition when the inline attachment has no filename\n---\n%s", rendered)
    }

    if true == strings.Contains(rendered, "Content-Disposition: inline; filename") {
        t.Fatalf("an inline attachment without a filename must not emit a filename parameter\n---\n%s", rendered)
    }
}

func TestRenderMessage_InlineImageRelatedTypeMatchesAlternativeRoot(t *testing.T) {
    payload, renderErr := RenderMessage(mailercontract.Message{
        From:    mailercontract.Address{Email: "shop@example.com"},
        To:      []mailercontract.Address{{Email: "ada@example.com"}},
        Subject: "Branded",
        Text:    "plain fallback",
        Html:    "<img src=\"cid:logo\"> hello",
        Attachments: []mailercontract.Attachment{
            {Filename: "logo.png", ContentType: "image/png", Content: []byte("png"), ContentId: "logo"},
        },
    })
    if nil != renderErr {
        t.Fatalf("render: %v", renderErr)
    }

    rendered := string(payload)

    if false == strings.Contains(rendered, "multipart/related; type=\"multipart/alternative\";") {
        t.Fatalf("expected related type to match the multipart/alternative root\n---\n%s", rendered)
    }

    if true == strings.Contains(rendered, "type=\"text/html\"") {
        t.Fatalf("related type must not claim text/html when the root is multipart/alternative\n---\n%s", rendered)
    }
}

func TestRenderMessage_ContentIdAlreadyBracketedIsNotDoubleWrapped(t *testing.T) {
    payload, renderErr := RenderMessage(mailercontract.Message{
        From: mailercontract.Address{Email: "shop@example.com"},
        To:   []mailercontract.Address{{Email: "ada@example.com"}},
        Html: "<img src=\"cid:logo@host\">",
        Attachments: []mailercontract.Attachment{
            {Filename: "logo.png", ContentType: "image/png", Content: []byte("x"), ContentId: "<logo@host>"},
        },
    })
    if nil != renderErr {
        t.Fatalf("render: %v", renderErr)
    }

    rendered := string(payload)

    if false == strings.Contains(rendered, "Content-ID: <logo@host>") {
        t.Fatalf("expected a single set of angle brackets around the content id\n---\n%s", rendered)
    }

    if true == strings.Contains(rendered, "<<") || true == strings.Contains(rendered, ">>") {
        t.Fatalf("content id must not be double-wrapped\n---\n%s", rendered)
    }
}

func TestRenderMessage_InlineAndRegularAttachmentNestRelatedInsideMixed(t *testing.T) {
    payload, renderErr := RenderMessage(mailercontract.Message{
        From:    mailercontract.Address{Email: "shop@example.com"},
        To:      []mailercontract.Address{{Email: "ada@example.com"}},
        Subject: "Invoice",
        Html:    "<img src=\"cid:logo\"> see attached",
        Attachments: []mailercontract.Attachment{
            {Filename: "logo.png", ContentType: "image/png", Content: []byte("png"), ContentId: "logo"},
            {Filename: "invoice.pdf", ContentType: "application/pdf", Content: []byte("pdf")},
        },
    })
    if nil != renderErr {
        t.Fatalf("render: %v", renderErr)
    }

    topHeader, bodyReader := splitMimeHeaderAndBody(t, payload)

    topMediaType, topParameters, parseErr := mime.ParseMediaType(topHeader.Get("Content-Type"))
    if nil != parseErr {
        t.Fatalf("parse top content-type: %v", parseErr)
    }
    if "multipart/mixed" != topMediaType {
        t.Fatalf("expected top-level multipart/mixed, got %q", topMediaType)
    }

    mixedReader := multipart.NewReader(bodyReader, topParameters["boundary"])

    relatedPart, relatedErr := mixedReader.NextPart()
    if nil != relatedErr {
        t.Fatalf("read first mixed part: %v", relatedErr)
    }
    relatedMediaType, relatedParameters, relatedParseErr := mime.ParseMediaType(relatedPart.Header.Get("Content-Type"))
    if nil != relatedParseErr {
        t.Fatalf("parse first part content-type: %v", relatedParseErr)
    }
    if "multipart/related" != relatedMediaType {
        t.Fatalf("expected first mixed part to be multipart/related, got %q", relatedMediaType)
    }

    relatedReader := multipart.NewReader(relatedPart, relatedParameters["boundary"])

    bodyPart, bodyPartErr := relatedReader.NextPart()
    if nil != bodyPartErr {
        t.Fatalf("read related body part: %v", bodyPartErr)
    }
    if false == strings.HasPrefix(bodyPart.Header.Get("Content-Type"), "text/html") {
        t.Fatalf("expected related body part to be text/html, got %q", bodyPart.Header.Get("Content-Type"))
    }

    imagePart, imagePartErr := relatedReader.NextPart()
    if nil != imagePartErr {
        t.Fatalf("read related image part: %v", imagePartErr)
    }
    if "<logo>" != imagePart.Header.Get("Content-Id") {
        t.Fatalf("expected inline image Content-ID <logo>, got %q", imagePart.Header.Get("Content-Id"))
    }

    pdfPart, pdfPartErr := mixedReader.NextPart()
    if nil != pdfPartErr {
        t.Fatalf("read second mixed part: %v", pdfPartErr)
    }
    if false == strings.HasPrefix(pdfPart.Header.Get("Content-Disposition"), "attachment") {
        t.Fatalf("expected the regular attachment to keep Content-Disposition: attachment, got %q", pdfPart.Header.Get("Content-Disposition"))
    }
}

func splitMimeHeaderAndBody(t *testing.T, payload []byte) (textproto.MIMEHeader, *bytes.Reader) {
    t.Helper()

    reader := bufio.NewReader(bytes.NewReader(payload))
    header, parseErr := textproto.NewReader(reader).ReadMIMEHeader()
    if nil != parseErr {
        t.Fatalf("parse mime header: %v", parseErr)
    }

    remaining, readErr := io.ReadAll(reader)
    if nil != readErr {
        t.Fatalf("read mime body: %v", readErr)
    }

    return header, bytes.NewReader(remaining)
}

func TestRenderMessage_QuotedPrintableKeepsLinesWithinSmtpLimit(t *testing.T) {
    payload, renderErr := RenderMessage(mailercontract.Message{
        From:    mailercontract.Address{Email: "shop@example.com"},
        To:      []mailercontract.Address{{Email: "ada@example.com"}},
        Subject: "Long",
        Text:    strings.Repeat("a", 4000),
    })
    if nil != renderErr {
        t.Fatalf("render: %v", renderErr)
    }

    for _, line := range strings.Split(string(payload), "\r\n") {
        if 998 < len(line) {
            t.Fatalf("rendered line exceeds the SMTP 998-character limit: %d", len(line))
        }
    }
}

func TestRenderMessage_FoldsLongFirstHeaderToken(t *testing.T) {
    longToken := strings.Repeat("A", 995)

    payload, renderErr := RenderMessage(mailercontract.Message{
        From:    mailercontract.Address{Email: "shop@example.com"},
        To:      []mailercontract.Address{{Email: "ada@example.com"}},
        Subject: "Hello",
        Text:    "body",
        Headers: map[string]string{"X-Tracking-Id": longToken + " tail"},
    })
    if nil != renderErr {
        t.Fatalf("render: %v", renderErr)
    }

    for _, line := range strings.Split(string(payload), "\r\n") {
        if 998 < len(line) {
            t.Fatalf("rendered header line exceeds the RFC 5322 limit: %d", len(line))
        }
    }
}

func TestRenderMessage_RejectsOverlongSpacelessHeaderToken(t *testing.T) {
    spacelessToken := strings.Repeat("A", 998)

    _, renderErr := RenderMessage(mailercontract.Message{
        From:    mailercontract.Address{Email: "shop@example.com"},
        To:      []mailercontract.Address{{Email: "ada@example.com"}},
        Subject: "Hello",
        Text:    "body",
        Headers: map[string]string{"X-Tracking-Id": spacelessToken},
    })
    if nil == renderErr {
        t.Fatalf("expected a refusal for a 998-byte token, which a continuation line cannot carry whole")
    }
}

func TestRenderMessage_WritesLongAsciiCustomHeaderVerbatim(t *testing.T) {
    unsubscribeUrl := "<https://example.com/unsubscribe?token=" + strings.Repeat("a", 200) + ">"
    longestToken := strings.Repeat("B", 997)

    payload, renderErr := RenderMessage(mailercontract.Message{
        From:    mailercontract.Address{Email: "shop@example.com"},
        To:      []mailercontract.Address{{Email: "ada@example.com"}},
        Subject: "Hello",
        Text:    "body",
        Headers: map[string]string{
            "List-Unsubscribe": unsubscribeUrl,
            "X-Tracking-Id":    longestToken,
            "X-Greeting":       "Bună ziua",
        },
    })
    if nil != renderErr {
        t.Fatalf("render: %v", renderErr)
    }

    rendered := string(payload)
    if false == strings.Contains(rendered, unsubscribeUrl) {
        t.Fatalf("expected the List-Unsubscribe url written verbatim, got:\n%s", rendered)
    }
    if false == strings.Contains(rendered, "\r\n "+longestToken+"\r\n") {
        t.Fatalf("expected the 997-byte token kept whole on its continuation line")
    }
    if false == strings.Contains(rendered, mime.QEncoding.Encode("utf-8", "Bună ziua")) {
        t.Fatalf("expected the non-ASCII custom header encoded, got:\n%s", rendered)
    }

    header, parseErr := textproto.NewReader(bufio.NewReader(bytes.NewReader(payload))).ReadMIMEHeader()
    if nil != parseErr {
        t.Fatalf("parse headers: %v", parseErr)
    }
    if unsubscribeUrl != strings.TrimSpace(header.Get("List-Unsubscribe")) {
        t.Fatalf("List-Unsubscribe read back as %q", header.Get("List-Unsubscribe"))
    }

    nonAsciiPayload, nonAsciiErr := RenderMessage(mailercontract.Message{
        From:    mailercontract.Address{Email: "shop@example.com"},
        To:      []mailercontract.Address{{Email: "ada@example.com"}},
        Subject: "Comandă nouă",
        Text:    "body",
    })
    if nil != nonAsciiErr {
        t.Fatalf("render: %v", nonAsciiErr)
    }
    if false == strings.Contains(string(nonAsciiPayload), "Subject: "+mime.QEncoding.Encode("utf-8", "Comandă nouă")) {
        t.Fatalf("expected the non-ASCII subject encoded, got:\n%s", nonAsciiPayload)
    }
}

func TestRenderMessage_RejectsOverlongInlineContentId(t *testing.T) {
    overlongContentId := strings.Repeat("a", 1200)

    _, renderErr := RenderMessage(mailercontract.Message{
        From: mailercontract.Address{Email: "shop@example.com"},
        To:   []mailercontract.Address{{Email: "ada@example.com"}},
        Html: "<img src=\"cid:logo\">",
        Attachments: []mailercontract.Attachment{
            {Filename: "logo.png", ContentType: "image/png", Content: []byte("png"), ContentId: overlongContentId},
        },
    })
    if nil == renderErr {
        t.Fatalf("expected an error for an overlong inline Content-ID, got nil")
    }

    if false == strings.Contains(renderErr.Error(), "Content-ID") {
        t.Fatalf("expected the error to mention the Content-ID, got: %v", renderErr)
    }
}

func TestRenderMessage_RejectsInlineContentIdWithWhitespace(t *testing.T) {
    _, renderErr := RenderMessage(mailercontract.Message{
        From: mailercontract.Address{Email: "shop@example.com"},
        To:   []mailercontract.Address{{Email: "ada@example.com"}},
        Html: "<img src=\"cid:logo\">",
        Attachments: []mailercontract.Attachment{
            {Filename: "logo.png", ContentType: "image/png", Content: []byte("png"), ContentId: "bad id"},
        },
    })
    if nil == renderErr {
        t.Fatalf("expected an error for a Content-ID containing whitespace, got nil")
    }

    if false == strings.Contains(renderErr.Error(), "Content-ID") {
        t.Fatalf("expected the error to mention the Content-ID, got: %v", renderErr)
    }
}

func TestRenderMessage_RejectsInlineContentIdWithUnmatchedAngleBracket(t *testing.T) {
    for _, contentId := range []string{">x<", "a<b>c", "<a><b>", "<>"} {
        _, renderErr := RenderMessage(mailercontract.Message{
            From: mailercontract.Address{Email: "shop@example.com"},
            To:   []mailercontract.Address{{Email: "ada@example.com"}},
            Html: "<img src=\"cid:logo\">",
            Attachments: []mailercontract.Attachment{
                {Filename: "logo.png", ContentType: "image/png", Content: []byte("png"), ContentId: contentId},
            },
        })
        if nil == renderErr {
            t.Fatalf("expected an error for a malformed Content-ID %q, got nil", contentId)
        }

        if false == strings.Contains(renderErr.Error(), "Content-ID") {
            t.Fatalf("expected the error to mention the Content-ID for %q, got: %v", contentId, renderErr)
        }
    }
}

func TestRenderMessage_AcceptsLongButFoldableInlineContentId(t *testing.T) {
    longContentId := strings.Repeat("a", 600)

    payload, renderErr := RenderMessage(mailercontract.Message{
        From: mailercontract.Address{Email: "shop@example.com"},
        To:   []mailercontract.Address{{Email: "ada@example.com"}},
        Html: "<img src=\"cid:logo\">",
        Attachments: []mailercontract.Attachment{
            {Filename: "logo.png", ContentType: "image/png", Content: []byte("png"), ContentId: longContentId},
        },
    })
    if nil != renderErr {
        t.Fatalf("render: %v", renderErr)
    }

    rendered := string(payload)

    if false == strings.Contains(rendered, "Content-Disposition: inline") {
        t.Fatalf("expected the attachment to render as inline\n---\n%s", rendered)
    }

    for _, line := range strings.Split(rendered, "\r\n") {
        if 998 < len(line) {
            t.Fatalf("rendered Content-ID line exceeds the RFC 5322 limit: %d", len(line))
        }
    }
}

func TestRenderMessage_EncodesEspecialsInOverlongAsciiDisplayName(t *testing.T) {
    name := strings.Repeat("a", 30) + ",(b);d" + strings.Repeat("c", 40)

    payload, renderErr := RenderMessage(mailercontract.Message{
        From:    mailercontract.Address{Name: name, Email: "from@example.com"},
        To:      []mailercontract.Address{{Email: "to@example.com"}},
        Subject: "Hi",
        Text:    "body",
    })
    if nil != renderErr {
        t.Fatalf("render: %v", renderErr)
    }

    header, parseErr := textproto.NewReader(bufio.NewReader(bytes.NewReader(payload))).ReadMIMEHeader()
    if nil != parseErr {
        t.Fatalf("parse headers: %v", parseErr)
    }

    fromHeader := header.Get("From")

    for _, especial := range []string{",", "(", ")", ";"} {
        if true == strings.Contains(fromHeader, especial) {
            t.Fatalf("From header leaked RFC 2047 especial %q into a phrase-context encoded-word: %q", especial, fromHeader)
        }
    }

    if false == strings.Contains(fromHeader, "=2C") {
        t.Fatalf("the comma in the display name was not Q-encoded as =2C: %q", fromHeader)
    }

    decoded, decodeErr := new(mime.WordDecoder).DecodeHeader(fromHeader)
    if nil != decodeErr {
        t.Fatalf("decode From: %v", decodeErr)
    }
    if false == strings.Contains(decoded, name) {
        t.Fatalf("display name did not round-trip through the encoded-words; got %q", decoded)
    }
}

func TestRenderMessage_FoldsLongAsciiSubject(t *testing.T) {
    payload, renderErr := RenderMessage(mailercontract.Message{
        From:    mailercontract.Address{Email: "shop@example.com"},
        To:      []mailercontract.Address{{Email: "ada@example.com"}},
        Subject: strings.TrimSpace(strings.Repeat("word ", 60)),
        Text:    "body",
    })
    if nil != renderErr {
        t.Fatalf("render: %v", renderErr)
    }

    sawFoldedSubject := false
    for _, line := range strings.Split(string(payload), "\r\n") {
        if 998 < len(line) {
            t.Fatalf("rendered header line exceeds the RFC 5322 limit: %d", len(line))
        }
        if true == strings.HasPrefix(line, " word") {
            sawFoldedSubject = true
        }
    }

    if false == sawFoldedSubject {
        t.Fatalf("expected the long subject to be folded onto continuation lines")
    }
}

func TestRenderMessage_SkipsEmptyBodyPartWithAttachments(t *testing.T) {
    payload, renderErr := RenderMessage(mailercontract.Message{
        From: mailercontract.Address{Email: "shop@example.com"},
        To:   []mailercontract.Address{{Email: "ada@example.com"}},
        Attachments: []mailercontract.Attachment{
            {Filename: "a.txt", Content: []byte("hello")},
        },
    })
    if nil != renderErr {
        t.Fatalf("render: %v", renderErr)
    }

    rendered := string(payload)
    if true == strings.Contains(rendered, "text/plain; charset=utf-8") {
        t.Fatalf("expected no empty text/plain body part when the body is empty, got:\n%s", rendered)
    }

    if false == strings.Contains(rendered, "Content-Disposition: attachment") {
        t.Fatalf("expected the attachment part to be present")
    }
}

func TestRenderMessage_LongAsciiDisplayNameStaysUnderHardLineLimit(t *testing.T) {
    name := strings.Repeat("A", 2000)

    payload, renderErr := RenderMessage(mailercontract.Message{
        From:    mailercontract.Address{Name: name, Email: "from@example.com"},
        To:      []mailercontract.Address{{Email: "to@example.com"}},
        Subject: "hello",
        Text:    "body",
    })
    if nil != renderErr {
        t.Fatalf("render: %v", renderErr)
    }

    for _, line := range strings.Split(string(payload), "\r\n") {
        if 998 < len(line) {
            t.Fatalf("header line exceeds the 998-octet hard limit: %d octets", len(line))
        }
    }

    header, parseErr := textproto.NewReader(bufio.NewReader(bytes.NewReader(payload))).ReadMIMEHeader()
    if nil != parseErr {
        t.Fatalf("parse headers: %v", parseErr)
    }

    decoded, decodeErr := new(mime.WordDecoder).DecodeHeader(header.Get("From"))
    if nil != decodeErr {
        t.Fatalf("decode from: %v", decodeErr)
    }

    if false == strings.Contains(decoded, name) {
        t.Fatalf("display name did not round-trip through encoded-word chunking")
    }
}

func TestRenderMessage_LongAsciiAttachmentFilenameStaysUnderHardLineLimit(t *testing.T) {
    filename := strings.Repeat("A", 2000) + ".txt"

    payload, renderErr := RenderMessage(mailercontract.Message{
        From: mailercontract.Address{Email: "shop@example.com"},
        To:   []mailercontract.Address{{Email: "ada@example.com"}},
        Text: "see attached",
        Attachments: []mailercontract.Attachment{
            {Filename: filename, ContentType: "text/plain", Content: []byte("data")},
        },
    })
    if nil != renderErr {
        t.Fatalf("render: %v", renderErr)
    }

    for _, line := range strings.Split(string(payload), "\r\n") {
        if 998 < len(line) {
            t.Fatalf("rendered line exceeds the 998-octet hard limit: %d octets", len(line))
        }
    }

    if false == strings.Contains(string(payload), "filename*0*=UTF-8''") {
        t.Fatalf("expected RFC 2231 continuation form for an overlong filename")
    }
}

func TestRenderMessage_LongUnfoldableAddressStaysWithinHardLineLimit(t *testing.T) {
    longEmail := "user@" + strings.Repeat("x", 1200) + ".example.com"

    payload, renderErr := RenderMessage(mailercontract.Message{
        From:    mailercontract.Address{Email: longEmail},
        To:      []mailercontract.Address{{Email: "recipient@example.com"}},
        Subject: "Test",
        Text:    "body",
    })
    if nil != renderErr {
        t.Fatalf("RenderMessage returned an error: %v", renderErr)
    }

    for _, line := range strings.Split(string(payload), lineBreak) {
        if len(line) > maxHardHeaderLineLength {
            t.Fatalf(
                "emitted a %d-octet line, exceeding the RFC 5322 %d-octet hard limit: %.80q...",
                len(line),
                maxHardHeaderLineLength,
                line,
            )
        }
    }
}

func TestFoldHeaderLine_HardWrapPreservesValueBytes(t *testing.T) {
    word := strings.Repeat("a", 3000)
    folded := foldHeaderLine("X-Token", word)

    var rebuilt strings.Builder
    for index, line := range strings.Split(folded, lineBreak) {
        segment := line
        if 0 == index {
            segment = strings.TrimPrefix(line, "X-Token:")
        }
        rebuilt.WriteString(strings.TrimPrefix(segment, " "))

        if len(line) > maxHardHeaderLineLength {
            t.Fatalf("folded line %d is %d octets, exceeding the %d-octet hard limit", index, len(line), maxHardHeaderLineLength)
        }
    }

    if rebuilt.String() != word {
        t.Fatalf("hard-wrapping corrupted the value: rebuilt %d bytes, expected %d", rebuilt.Len(), len(word))
    }
}

func TestRenderMessage_EncodesEspecialsInNonAsciiDisplayName(t *testing.T) {
    name := "Müller, Inc. (test); <x>"

    payload, renderErr := RenderMessage(mailercontract.Message{
        From:    mailercontract.Address{Name: name, Email: "from@example.com"},
        To:      []mailercontract.Address{{Email: "to@example.com"}},
        Subject: "Hi",
        Text:    "body",
    })
    if nil != renderErr {
        t.Fatalf("render: %v", renderErr)
    }

    header, parseErr := textproto.NewReader(bufio.NewReader(bytes.NewReader(payload))).ReadMIMEHeader()
    if nil != parseErr {
        t.Fatalf("parse headers: %v", parseErr)
    }

    fromHeader := header.Get("From")

    for _, especial := range []string{",", "(", ")", ";"} {
        if true == strings.Contains(fromHeader, especial) {
            t.Fatalf("non-ASCII From display name leaked RFC 2047 especial %q into a phrase-context encoded-word: %q", especial, fromHeader)
        }
    }

    decoded, decodeErr := new(mime.WordDecoder).DecodeHeader(fromHeader)
    if nil != decodeErr {
        t.Fatalf("decode From: %v", decodeErr)
    }
    if false == strings.Contains(decoded, name) {
        t.Fatalf("display name did not round-trip through the encoded-words; got %q", decoded)
    }
}

func TestRenderMessage_DoesNotSplitMultibyteRuneAcrossEncodedWords(t *testing.T) {
    name := strings.Repeat("a", 57) + "ă" + strings.Repeat("b", 10)

    payload, renderErr := RenderMessage(mailercontract.Message{
        From:    mailercontract.Address{Name: name, Email: "from@example.com"},
        To:      []mailercontract.Address{{Email: "to@example.com"}},
        Subject: "Hi",
        Text:    "body",
    })
    if nil != renderErr {
        t.Fatalf("render: %v", renderErr)
    }

    header, parseErr := textproto.NewReader(bufio.NewReader(bytes.NewReader(payload))).ReadMIMEHeader()
    if nil != parseErr {
        t.Fatalf("parse headers: %v", parseErr)
    }

    fromHeader := header.Get("From")

    words := regexp.MustCompile(`=\?utf-8\?q\?.*?\?=`).FindAllString(fromHeader, -1)
    if 2 > len(words) {
        t.Fatalf("expected the long non-ASCII display name to chunk into multiple encoded-words, got %d: %q", len(words), fromHeader)
    }

    decoder := new(mime.WordDecoder)
    for _, word := range words {
        decodedWord, decodeErr := decoder.Decode(word)
        if nil != decodeErr {
            t.Fatalf("decode encoded-word %q: %v", word, decodeErr)
        }

        if false == utf8.ValidString(decodedWord) {
            t.Fatalf("encoded-word %q decoded to invalid UTF-8 — a multi-byte rune was split across adjacent encoded-words", word)
        }
    }

    full, decodeErr := decoder.DecodeHeader(fromHeader)
    if nil != decodeErr {
        t.Fatalf("decode From: %v", decodeErr)
    }
    if false == strings.Contains(full, name) {
        t.Fatalf("display name did not round-trip; got %q", full)
    }
}

func TestRenderMessage_EmitsACustomHeaderKeyTrimmed(t *testing.T) {
    payload, renderErr := RenderMessage(mailercontract.Message{
        From:    mailercontract.Address{Email: "shop@example.com"},
        To:      []mailercontract.Address{{Email: "ada@example.com"}},
        Text:    "body",
        Headers: map[string]string{" X-Campaign ": "welcome", "Message-ID ": "<id@example.com>"},
    })
    if nil != renderErr {
        t.Fatalf("render: %v", renderErr)
    }

    rendered := string(payload)

    if false == strings.Contains(rendered, "\r\nX-Campaign: welcome\r\n") {
        t.Fatalf("expected the trimmed key, got:\n%s", rendered)
    }

    if false == strings.Contains(rendered, "\r\nMessage-ID: <id@example.com>\r\n") || 1 != strings.Count(rendered, "Message-ID") {
        t.Fatalf("expected one Message-ID under the trimmed key, got:\n%s", rendered)
    }
}

func TestRenderMessage_RefusesAHeaderKeyThatIsNotAFieldName(t *testing.T) {
    for _, key := range []string{"", "   ", "X Campaign", "X-Campaign:", "X-Ca\x7fmpaign", "X-Cämpaign", "X-A\r\nBcc"} {
        _, renderErr := RenderMessage(mailercontract.Message{
            From:    mailercontract.Address{Email: "shop@example.com"},
            To:      []mailercontract.Address{{Email: "ada@example.com"}},
            Text:    "body",
            Headers: map[string]string{key: "value"},
        })
        if nil == renderErr || false == strings.Contains(renderErr.Error(), "mailer header name") {
            t.Fatalf("%q: expected the key refused, got %v", key, renderErr)
        }
    }
}

func TestRenderMessage_AnAttachmentWithoutANameOmitsTheFilenameParameter(t *testing.T) {
    for _, filename := range []string{"", `"\`} {
        payload, renderErr := RenderMessage(mailercontract.Message{
            From: mailercontract.Address{Email: "shop@example.com"},
            To:   []mailercontract.Address{{Email: "ada@example.com"}},
            Text: "see attached",
            Attachments: []mailercontract.Attachment{
                {Filename: filename, ContentType: "application/pdf", Content: []byte("pdf")},
            },
        })
        if nil != renderErr {
            t.Fatalf("%q: render: %v", filename, renderErr)
        }

        rendered := string(payload)

        if false == strings.Contains(rendered, "\r\nContent-Disposition: attachment\r\n") || true == strings.Contains(rendered, "filename") {
            t.Fatalf("%q: expected a bare attachment disposition, got:\n%s", filename, rendered)
        }
    }
}

func TestRenderMessage_AMessageIdUnderTwoSpellingsIsRefusedNamingTheHeader(t *testing.T) {
    _, renderErr := RenderMessage(mailercontract.Message{
        From:    mailercontract.Address{Email: "shop@example.com"},
        To:      []mailercontract.Address{{Email: "ada@example.com"}},
        Subject: "Welcome",
        Text:    "Hello",
        Headers: map[string]string{"Message-ID": "<one@example.com>", "message-id": "<two@example.com>"},
    })
    if nil == renderErr || false == strings.Contains(renderErr.Error(), "Message-ID header is set under more than one spelling") {
        t.Fatalf("expected the second spelling refused naming the header, got %v", renderErr)
    }
}

func TestRenderMessage_ABlankCallerMessageIdIsReplacedByAMintedOne(t *testing.T) {
    message := mailercontract.Message{
        From:    mailercontract.Address{Email: "shop@example.com"},
        To:      []mailercontract.Address{{Email: "ada@example.com"}},
        Subject: "Welcome",
        Text:    "Hello",
        Headers: map[string]string{"Message-Id": "  "},
    }

    messageId := messageIdOf(message)
    if false == strings.HasPrefix(messageId, "<") || false == strings.HasSuffix(messageId, "@example.com>") {
        t.Fatalf("expected a minted Message-ID for a blank caller value, got %q", messageId)
    }

    payload, renderErr := renderMessage(message, messageId)
    if nil != renderErr {
        t.Fatalf("render: %v", renderErr)
    }

    if 1 != strings.Count(strings.ToLower(string(payload)), "message-id:") || false == strings.Contains(string(payload), "Message-ID: "+messageId) {
        t.Fatalf("expected one Message-ID header carrying the minted id, got\n%s", payload)
    }
}

func TestRenderMessage_RejectsANonAsciiRuneOrAnInvalidByteInAnInlineContentId(t *testing.T) {
    for _, contentId := range []string{"logö", "<lo\xffgo>"} {
        payload, renderErr := RenderMessage(mailercontract.Message{
            From: mailercontract.Address{Email: "shop@example.com"},
            To:   []mailercontract.Address{{Email: "ada@example.com"}},
            Html: "<img src=\"cid:logo\">",
            Attachments: []mailercontract.Attachment{
                {Filename: "logo.png", ContentType: "image/png", Content: []byte("png"), ContentId: contentId},
            },
        })
        if nil == renderErr || false == strings.Contains(renderErr.Error(), "outside printable ascii") {
            t.Fatalf("expected the Content-ID %q refused naming printable ascii, got %v:\n%s", contentId, renderErr, payload)
        }
    }
}

func TestRenderMessage_RejectsANonAsciiAddressAndAcceptsAPunycodeDomain(t *testing.T) {
    for _, email := range []string{"jörg@example.com", "jorg@müller.de", "jo\xffrg@example.com"} {
        for name, message := range map[string]mailercontract.Message{
            "from":     {From: mailercontract.Address{Email: email}, To: []mailercontract.Address{{Email: "ada@example.com"}}},
            "to":       {From: mailercontract.Address{Email: "shop@example.com"}, To: []mailercontract.Address{{Email: email}}},
            "cc":       {From: mailercontract.Address{Email: "shop@example.com"}, Cc: []mailercontract.Address{{Email: email}}},
            "reply-to": {From: mailercontract.Address{Email: "shop@example.com"}, To: []mailercontract.Address{{Email: "ada@example.com"}}, ReplyTo: mailercontract.Address{Email: email}},
        } {
            payload, renderErr := RenderMessage(message)
            if nil == renderErr || false == strings.Contains(renderErr.Error(), "outside printable ascii") {
                t.Fatalf("%s %q: expected the address refused naming printable ascii, got %v:\n%s", name, email, renderErr, payload)
            }
        }
    }

    payload, renderErr := RenderMessage(mailercontract.Message{
        From: mailercontract.Address{Email: "shop@example.com"},
        To:   []mailercontract.Address{{Name: "Jörg", Email: "jorg@xn--mller-kva.de"}},
        Text: "body",
    })
    if nil != renderErr || false == strings.Contains(string(payload), "<jorg@xn--mller-kva.de>") {
        t.Fatalf("expected the punycode domain and a non-ascii display name accepted, got %v:\n%s", renderErr, payload)
    }
}

func TestRenderMessage_AListOfOnlyEmptyAddressesWritesNoHeaderLine(t *testing.T) {
    payload, renderErr := RenderMessage(mailercontract.Message{
        From: mailercontract.Address{Email: "shop@example.com"},
        To:   []mailercontract.Address{{Name: "Nobody"}},
        Cc:   []mailercontract.Address{{}},
        Bcc:  []mailercontract.Address{{Email: "ada@example.com"}},
        Text: "body",
    })
    if nil != renderErr {
        t.Fatalf("render: %v", renderErr)
    }

    for _, line := range strings.Split(string(payload), "\r\n") {
        if true == strings.HasPrefix(line, "To:") || true == strings.HasPrefix(line, "Cc:") {
            t.Fatalf("expected no To or Cc header line, got %q:\n%s", line, payload)
        }
    }
}

func TestRenderMessage_AHeaderEndingInASpaceAtTheFoldColumnWritesNoWhiteSpaceOnlyLine(t *testing.T) {
    /* "Subject: " is 9 columns, so a 69-byte value fills the line to 78 before its trailing space */
    for _, subject := range []string{strings.Repeat("a", 69) + " ", strings.Repeat("a", 69) + "   ", strings.Repeat("a", 60) + " " + strings.Repeat("b", 8) + " ", strings.Repeat("abcd ", 13) + "abcd \t", strings.Repeat("abcd ", 13) + "abcd \t\t "} {
        message := deliverableMessage(subject)

        payload, renderErr := RenderMessage(message)
        if nil != renderErr {
            t.Fatalf("render: %v", renderErr)
        }

        for _, line := range strings.Split(string(payload), "\r\n") {
            if "" != line && "" == strings.TrimLeft(line, " \t") {
                t.Fatalf("expected no line of white space only for subject %q, got %q", subject, payload)
            }
        }
    }
}

func TestRenderMessage_RefusesAnAttachmentContentTypeOutsidePrintableAsciiOrTooLong(t *testing.T) {
    for name, contentType := range map[string]string{
        "non-ascii":  "text/plain; name=\"é\"",
        "control":    "text/plain;\x01",
        "line break": "text/plain\r\nX-Injected: yes",
        "overlong":   "application/x-" + strings.Repeat("a", 990),
    } {
        message := deliverableMessage("attachment")
        message.Attachments = []mailercontract.Attachment{{Filename: "a.bin", ContentType: contentType, Content: []byte("x")}}

        if _, renderErr := RenderMessage(message); nil == renderErr {
            t.Fatalf("%s: expected the media type refused", name)
        }
    }

    message := deliverableMessage("attachment")
    message.Attachments = []mailercontract.Attachment{{Filename: "a.txt", ContentType: "text/plain; charset=\"utf-8\"", Content: []byte("x")}}
    if _, renderErr := RenderMessage(message); nil != renderErr {
        t.Fatalf("expected a printable media type kept, got %v", renderErr)
    }
}

func TestRenderMessage_AnAsciiDisplayNameKeepsItsQuotesAndBackslashes(t *testing.T) {
    const name = `Ion "Nelu" Pop \ Co`

    payload, renderErr := RenderMessage(mailercontract.Message{
        From: mailercontract.Address{Name: name, Email: "from@example.com"},
        To:   []mailercontract.Address{{Email: "to@example.com"}},
        Text: "body",
    })
    if nil != renderErr {
        t.Fatal(renderErr)
    }

    parsed, parseErr := mail.ReadMessage(bytes.NewReader(payload))
    if nil != parseErr {
        t.Fatal(parseErr)
    }

    from, fromErr := mail.ParseAddress(parsed.Header.Get("From"))
    if nil != fromErr || name != from.Name || "from@example.com" != from.Address {
        t.Fatalf("expected the name to round-trip, got %+v, %v from %q", from, fromErr, parsed.Header.Get("From"))
    }
}

func TestRenderMessage_StripsTheLineEndsOfAHeaderBeforeItIsEncoded(t *testing.T) {
    unsubscribe := "<https://example.com/unsubscribe?token=abc>"

    payload, renderErr := RenderMessage(mailercontract.Message{
        From:    mailercontract.Address{Email: "shop@example.com"},
        To:      []mailercontract.Address{{Email: "ada@example.com"}},
        Subject: "Hello\r\nBcc: victim@example.com",
        Text:    "body",
        Headers: map[string]string{"List-Unsubscribe": unsubscribe + "\n"},
    })
    if nil != renderErr {
        t.Fatalf("render: %v", renderErr)
    }

    for _, expected := range []string{"\r\nSubject: HelloBcc: victim@example.com\r\n", "\r\nList-Unsubscribe: " + unsubscribe + "\r\n"} {
        if false == strings.Contains(string(payload), expected) {
            t.Fatalf("expected %q in:\n%s", expected, payload)
        }
    }
}

package mailer

import (
    "crypto/rand"
    "encoding/base64"
    "encoding/hex"
    "maps"
    "mime"
    "mime/quotedprintable"
    "slices"
    "strconv"
    "strings"
    "time"
    "unicode/utf8"

    "github.com/precision-soft/melody/v4/exception"
    "github.com/precision-soft/melody/v4/internal"
    mailercontract "github.com/precision-soft/melody/v4/mailer/contract"
)

const lineBreak = "\r\n"

const maxHeaderLineLength = 78

const maxHardHeaderLineLength = 998

var reservedHeaders = map[string]struct{}{
    "from":                      {},
    "to":                        {},
    "cc":                        {},
    "bcc":                       {},
    "reply-to":                  {},
    "subject":                   {},
    "date":                      {},
    "mime-version":              {},
    "content-type":              {},
    "content-transfer-encoding": {},
    "content-disposition":       {},
}

/* RFC 2047 §5 forbids encoded-words inside the msg-id tokens of these headers, so they are emitted intact, still CRLF-stripped and folded by writeHeader, and never Q-encoded */
var structuredIdentifierHeaders = map[string]struct{}{
    "message-id":  {},
    "in-reply-to": {},
    "references":  {},
    "content-id":  {},
}

/* RenderMessage renders the message as the transports write it. */
func RenderMessage(message mailercontract.Message) ([]byte, error) {
    return renderMessage(message, messageIdOf(message))
}

func messageIdOf(message mailercontract.Message) string {
    if callerMessageId, _ := callerMessageIdOf(message.Headers); "" != callerMessageId {
        return callerMessageId
    }

    if "" == message.From.Email {
        return ""
    }

    return newMessageId(message.From.Email)
}

/* judgeUndeliveredMessage refuses, for a transport that delivers nothing, what the smtp transport would refuse: a message it cannot render or that names no recipient */
func judgeUndeliveredMessage(message mailercontract.Message) error {
    if _, renderErr := renderMessage(message, messageIdOf(message)); nil != renderErr {
        return renderErr
    }

    if 0 == len(recipients(message)) {
        return exception.NewError("mailer message has no recipients", nil, nil)
    }

    return nil
}

func renderMessage(message mailercontract.Message, messageId string) ([]byte, error) {
    if "" == message.From.Email {
        return nil, exception.NewError("mailer message has no sender", nil, nil)
    }

    if validationErr := validateAddresses(message); nil != validationErr {
        return nil, validationErr
    }

    var builder strings.Builder

    writeHeader(&builder, "From", formatAddress(message.From))

    /* an entry with an empty Email is skipped, so a list of only those writes no header line */
    if toList := formatAddressList(message.To); "" != toList {
        writeHeader(&builder, "To", toList)
    }

    if ccList := formatAddressList(message.Cc); "" != ccList {
        writeHeader(&builder, "Cc", ccList)
    }

    if "" != message.ReplyTo.Email {
        writeHeader(&builder, "Reply-To", formatAddress(message.ReplyTo))
    }

    writeHeader(&builder, "Subject", encodeHeaderText(headerSanitizer.Replace(message.Subject)))
    writeHeader(&builder, "Date", time.Now().Format(time.RFC1123Z))
    writeHeader(&builder, "MIME-Version", "1.0")

    callerMessageId, messageIdErr := callerMessageIdOf(message.Headers)
    if nil != messageIdErr {
        return nil, messageIdErr
    }

    if "" == callerMessageId {
        writeHeader(&builder, "Message-ID", messageId)
    }

    /* the custom headers are written in the order of their names, so one message renders to the same bytes every time */
    spellingByName := make(map[string]string, len(message.Headers))
    for _, rawKey := range slices.Sorted(maps.Keys(message.Headers)) {
        value := message.Headers[rawKey]

        /* the key is emitted as it is judged, trimmed, and refused when no parser reads it as a field name: " X-C " would read as a continuation of the previous header and "" as a line with no name */
        key := strings.TrimSpace(rawKey)
        if nameErr := validateHeaderName(key); nil != nameErr {
            return nil, nameErr
        }

        normalizedKey := strings.ToLower(key)
        if otherSpelling, isRepeated := spellingByName[normalizedKey]; true == isRepeated {
            return nil, exception.NewError("mailer message header is set under two spellings", map[string]any{"header": internal.BoundDiagnosticText(key), "otherSpelling": internal.BoundDiagnosticText(otherSpelling)}, nil)
        }
        spellingByName[normalizedKey] = key

        if _, reserved := reservedHeaders[normalizedKey]; true == reserved {
            return nil, exception.NewError("mailer message header is written from the message's own fields and cannot be set in Headers", map[string]any{"header": internal.BoundDiagnosticText(key)}, nil)
        }
        /* a blank Message-ID is the caller's absent one, the minted id written above in its place */
        if "message-id" == normalizedKey && "" == strings.TrimSpace(value) {
            continue
        }
        if _, structured := structuredIdentifierHeaders[normalizedKey]; true == structured {
            if identifierErr := validateStructuredIdentifierHeader(key, value); nil != identifierErr {
                return nil, identifierErr
            }
            /* the Message-ID is written as the receipt answers it, so the header and the receipt are one value */
            if "message-id" == normalizedKey {
                writeHeader(&builder, key, messageId)
                continue
            }
            writeHeader(&builder, key, value)
            continue
        }
        /* before the encoding is judged: a trailing newline alone would turn an ascii value into an encoded word */
        value = headerSanitizer.Replace(value)
        if tokenErr := validateCustomHeaderTokens(key, value); nil != tokenErr {
            return nil, tokenErr
        }
        writeHeader(&builder, key, mime.QEncoding.Encode("utf-8", value))
    }

    if 0 == len(message.Attachments) {
        writeBodyEntity(&builder, message)

        return []byte(builder.String()), nil
    }

    for _, attachment := range message.Attachments {
        if contentTypeErr := validateAttachmentContentType(attachment.ContentType); nil != contentTypeErr {
            return nil, contentTypeErr
        }
    }

    inlineAttachments, regularAttachments := partitionAttachments(message.Attachments)

    for _, attachment := range inlineAttachments {
        if contentIdErr := validateInlineContentId(attachment.ContentId); nil != contentIdErr {
            return nil, contentIdErr
        }
    }

    if 0 == len(regularAttachments) {
        /* only inline attachments: the multipart/related part is the whole message body */
        writeRelatedEntity(&builder, message, inlineAttachments)

        return []byte(builder.String()), nil
    }

    boundary := newBoundary()
    writeHeader(&builder, "Content-Type", "multipart/mixed; boundary=\""+boundary+"\"")
    builder.WriteString(lineBreak)

    if true == hasBody(message) || 0 < len(inlineAttachments) {
        builder.WriteString("--" + boundary + lineBreak)
        if 0 < len(inlineAttachments) {
            writeRelatedEntity(&builder, message, inlineAttachments)
        } else {
            writeBodyEntity(&builder, message)
        }
    }

    for _, attachment := range regularAttachments {
        builder.WriteString("--" + boundary + lineBreak)
        writeAttachment(&builder, attachment)
    }

    builder.WriteString("--" + boundary + "--" + lineBreak)

    return []byte(builder.String()), nil
}

func partitionAttachments(attachments []mailercontract.Attachment) ([]mailercontract.Attachment, []mailercontract.Attachment) {
    inline := make([]mailercontract.Attachment, 0, len(attachments))
    regular := make([]mailercontract.Attachment, 0, len(attachments))

    for _, attachment := range attachments {
        if "" != attachment.ContentId {
            inline = append(inline, attachment)

            continue
        }

        regular = append(regular, attachment)
    }

    return inline, regular
}

/* writeRelatedEntity writes a multipart/related entity (RFC 2387) wrapping the body and then the inline attachments; its type parameter is the media type of the root part writeBodyEntity emits. */
func writeRelatedEntity(builder *strings.Builder, message mailercontract.Message, inlineAttachments []mailercontract.Attachment) {
    boundary := newBoundary()
    builder.WriteString("Content-Type: multipart/related; type=\"" + bodyEntityRootType(message) + "\"; boundary=\"" + boundary + "\"" + lineBreak)
    builder.WriteString(lineBreak)

    builder.WriteString("--" + boundary + lineBreak)
    writeBodyEntity(builder, message)

    for _, attachment := range inlineAttachments {
        builder.WriteString("--" + boundary + lineBreak)
        writeAttachment(builder, attachment)
    }

    builder.WriteString("--" + boundary + "--" + lineBreak)
}

func hasBody(message mailercontract.Message) bool {
    return "" != message.Text || "" != message.Html
}

/* the media type of the entity writeBodyEntity emits, used as the multipart/related root type parameter */
func bodyEntityRootType(message mailercontract.Message) string {
    hasHtml := "" != message.Html
    hasText := "" != message.Text

    if true == hasHtml && true == hasText {
        return "multipart/alternative"
    }

    if true == hasHtml {
        return "text/html"
    }

    return "text/plain"
}

func writeBodyEntity(builder *strings.Builder, message mailercontract.Message) {
    hasHtml := "" != message.Html
    hasText := "" != message.Text

    if true == hasHtml && true == hasText {
        boundary := newBoundary()
        builder.WriteString("Content-Type: multipart/alternative; boundary=\"" + boundary + "\"" + lineBreak)
        builder.WriteString(lineBreak)
        writeTextPart(builder, boundary, "text/plain; charset=utf-8", message.Text)
        writeTextPart(builder, boundary, "text/html; charset=utf-8", message.Html)
        builder.WriteString("--" + boundary + "--" + lineBreak)

        return
    }

    if true == hasHtml {
        writeTextBody(builder, "text/html; charset=utf-8", message.Html)

        return
    }

    writeTextBody(builder, "text/plain; charset=utf-8", message.Text)
}

func recipients(message mailercontract.Message) []string {
    emails := make([]string, 0, len(message.To)+len(message.Cc)+len(message.Bcc))
    emails = appendEmails(emails, message.To)
    emails = appendEmails(emails, message.Cc)
    emails = appendEmails(emails, message.Bcc)

    return emails
}

func appendEmails(target []string, addresses []mailercontract.Address) []string {
    for _, address := range addresses {
        if "" != address.Email {
            target = append(target, address.Email)
        }
    }

    return target
}

var headerSanitizer = strings.NewReplacer("\r", "", "\n", "")

var phraseEscaper = strings.NewReplacer("\"", "\\\"", "\\", "\\\\")

var filenameSanitizer = strings.NewReplacer("\r", "", "\n", "", "\"", "", "\\", "")

func formatAddress(address mailercontract.Address) string {
    email := headerSanitizer.Replace(address.Email)

    if "" == address.Name {
        return email
    }

    return encodePhrase(address.Name) + " <" + email + ">"
}

func encodePhrase(name string) string {
    encoded := mime.QEncoding.Encode("utf-8", name)
    if encoded != name {
        return encodeWordChunks(name)
    }

    escaped := phraseEscaper.Replace(name)
    if true == hasOverlongToken(escaped) {
        return encodeWordChunks(name)
    }

    return "\"" + escaped + "\""
}

func formatAddressList(addresses []mailercontract.Address) string {
    parts := make([]string, 0, len(addresses))
    for _, address := range addresses {
        if "" == address.Email {
            continue
        }

        parts = append(parts, formatAddress(address))
    }

    return strings.Join(parts, ", ")
}

func writeHeader(builder *strings.Builder, name string, value string) {
    builder.WriteString(foldHeaderLine(headerSanitizer.Replace(name), headerSanitizer.Replace(value)))
    builder.WriteString(lineBreak)
}

/* callerMessageIdOf answers the caller's Message-ID trimmed, empty when it set none or a blank one, and refuses the header set under two spellings, which would leave the written value to the map's order */
func callerMessageIdOf(headers map[string]string) (string, error) {
    callerMessageId := ""
    spellings := 0

    for key, value := range headers {
        if "message-id" != strings.ToLower(strings.TrimSpace(key)) {
            continue
        }

        spellings++
        if 1 < spellings {
            return "", exception.NewError(
                "Message-ID header is set under more than one spelling",
                map[string]any{"header": "Message-ID"},
                nil,
            )
        }

        callerMessageId = strings.TrimSpace(value)
    }

    return callerMessageId, nil
}

func newMessageId(senderEmail string) string {
    buffer := make([]byte, 16)
    if _, readErr := rand.Read(buffer); nil != readErr {
        exception.Panic(exception.NewError("could not generate a message id", nil, readErr))
    }

    domain := "localhost"
    if separatorIndex := strings.LastIndexByte(senderEmail, '@'); -1 != separatorIndex && separatorIndex+1 < len(senderEmail) {
        domain = senderEmail[separatorIndex+1:]
    }

    return "<" + hex.EncodeToString(buffer) + "@" + headerSanitizer.Replace(domain) + ">"
}

const maxEncodedWordPayload = 60

func encodeHeaderText(value string) string {
    encoded := mime.QEncoding.Encode("utf-8", value)
    if encoded != value {
        return encoded
    }

    if false == hasOverlongToken(value) {
        return encoded
    }

    return encodeWordChunks(value)
}

func hasOverlongToken(value string) bool {
    for _, token := range strings.Split(value, " ") {
        if len(token) > maxEncodedWordPayload {
            return true
        }
    }

    return false
}

func encodeWordChunks(value string) string {
    var builder strings.Builder
    var word strings.Builder

    flushWord := func() {
        if 0 < builder.Len() {
            builder.WriteString(" ")
        }
        builder.WriteString("=?utf-8?q?")
        builder.WriteString(word.String())
        builder.WriteString("?=")
        word.Reset()
    }

    for _, runeValue := range value {
        token := encodeRune(runeValue)

        if 0 < word.Len() && maxEncodedWordPayload < (word.Len()+len(token)) {
            flushWord()
        }

        word.WriteString(token)
    }

    if 0 < word.Len() {
        flushWord()
    }

    return builder.String()
}

func encodeRune(runeValue rune) string {
    var token strings.Builder
    for _, encodedByte := range []byte(string(runeValue)) {
        token.WriteString(encodeQByte(encodedByte))
    }

    return token.String()
}

func encodeQByte(character byte) string {
    switch {
    case ' ' == character:
        return "_"
    case '=' == character || '?' == character || '_' == character:
        return "=" + strings.ToUpper(hex.EncodeToString([]byte{character}))
    case true == isEncodedWordEspecial(character):
        return "=" + strings.ToUpper(hex.EncodeToString([]byte{character}))
    case character > 0x20 && character < 0x7F:
        return string(character)
    default:
        return "=" + strings.ToUpper(hex.EncodeToString([]byte{character}))
    }
}

func isEncodedWordEspecial(character byte) bool {
    switch character {
    case '(', ')', '<', '>', '@', ',', ';', ':', '"', '/', '[', ']', '.', '\\':
        return true
    }

    return false
}

func foldHeaderLine(name string, value string) string {
    var builder strings.Builder

    builder.WriteString(name)
    builder.WriteString(":")

    lineLength := len(name) + 1

    for _, word := range strings.Split(value, " ") {
        /* an empty word is a space of a run or a trailing one, and a word may be tabs alone: folding before it could leave a continuation line of white space only, obsolete syntax (RFC 5322 3.2.2), so it stays on the line until the hard limit */
        foldLimit := maxHeaderLineLength
        if "" == strings.Trim(word, "\t") {
            foldLimit = maxHardHeaderLineLength
        }

        if lineLength+1+len(word) > foldLimit {
            builder.WriteString(lineBreak)
            builder.WriteString(" ")
            lineLength = 1
        } else {
            builder.WriteString(" ")
            lineLength++
        }

        for lineLength+len(word) > maxHardHeaderLineLength {
            split := runeSafeSplit(word, maxHardHeaderLineLength-lineLength)
            builder.WriteString(word[:split])
            builder.WriteString(lineBreak)
            builder.WriteString(" ")
            word = word[split:]
            lineLength = 1
        }

        builder.WriteString(word)
        lineLength += len(word)
    }

    return builder.String()
}

func runeSafeSplit(value string, limit int) int {
    if limit >= len(value) {
        return len(value)
    }

    if 1 > limit {
        limit = 1
    }

    split := limit
    for split > 0 && false == utf8.RuneStart(value[split]) {
        split--
    }

    if 0 == split {
        return limit
    }

    return split
}

func writeTextPart(builder *strings.Builder, boundary string, contentType string, body string) {
    builder.WriteString("--" + boundary + lineBreak)
    writeTextBody(builder, contentType, body)
}

func writeTextBody(builder *strings.Builder, contentType string, body string) {
    builder.WriteString("Content-Type: " + contentType + lineBreak)
    builder.WriteString("Content-Transfer-Encoding: quoted-printable" + lineBreak)
    builder.WriteString(lineBreak)
    builder.WriteString(encodeQuotedPrintable(body))
    builder.WriteString(lineBreak)
}

func writeAttachment(builder *strings.Builder, attachment mailercontract.Attachment) {
    contentType := attachment.ContentType
    if "" == contentType {
        contentType = "application/octet-stream"
    }

    builder.WriteString("Content-Type: " + contentType + lineBreak)
    builder.WriteString("Content-Transfer-Encoding: base64" + lineBreak)

    if "" != attachment.ContentId {
        writeHeader(builder, "Content-ID", bracketContentId(attachment.ContentId))
        if "" != attachment.Filename {
            builder.WriteString(dispositionHeaderLine("inline", attachment.Filename))
        } else {
            builder.WriteString("Content-Disposition: inline")
        }
        builder.WriteString(lineBreak)
    } else {
        builder.WriteString(dispositionHeaderLine("attachment", attachment.Filename))
        builder.WriteString(lineBreak)
    }

    builder.WriteString(lineBreak)
    builder.WriteString(encodeBase64Lines(attachment.Content))
    builder.WriteString(lineBreak)
}

/* validateAttachmentContentType refuses a media type the attachment's Content-Type line would carry as 8-bit, control or overlong bytes, since that line is written unencoded and unfolded */
func validateAttachmentContentType(contentType string) error {
    for index := 0; index < len(contentType); index++ {
        character := contentType[index]
        if (character < 0x20 && '\t' != character) || 0x7E < character {
            return exception.NewError("mailer attachment ContentType contains a control character or a byte outside printable ascii", map[string]any{"contentType": internal.BoundDiagnosticText(contentType)}, nil)
        }
    }

    if len("Content-Type: ")+len(contentType) > maxHardHeaderLineLength {
        return exception.NewError("mailer attachment ContentType is too long for one header line", map[string]any{"contentTypeBytes": len(contentType), "limitBytes": maxHardHeaderLineLength - len("Content-Type: ")}, nil)
    }

    return nil
}

/* validateHeaderName refuses a field name that is empty or carries a byte outside RFC 5322 ftext, the printable characters other than the colon */
func validateHeaderName(name string) error {
    if "" == name {
        return exception.NewError("mailer header name is empty", nil, nil)
    }

    for index := 0; index < len(name); index++ {
        if 33 > name[index] || 126 < name[index] || ':' == name[index] {
            return exception.NewError(
                "mailer header name carries a byte outside the printable characters other than the colon",
                map[string]any{"name": internal.BoundDiagnosticText(name)},
                nil,
            )
        }
    }

    return nil
}

/* writeHeader would not strip these, and folding would split a token too long for a continuation line */
func validateStructuredIdentifierHeader(name string, value string) error {
    for _, runeValue := range value {
        if '\t' == runeValue || '\r' == runeValue || '\n' == runeValue || runeValue < 0x20 || 0x7F == runeValue {
            return exception.NewError(name+" header contains a control character; a structured identifier header must contain only msg-id tokens separated by single spaces", nil, nil)
        }

        /* the msg-id grammar is printable ascii, and the header is written unencoded into a 7-bit header set */
        if 0x7E < runeValue {
            return exception.NewError(name+" header contains a character outside printable ascii; a structured identifier header is written unencoded", nil, nil)
        }
    }

    for _, token := range strings.Split(value, " ") {
        if 1+len(token) > maxHardHeaderLineLength {
            return exception.NewError(name+" header has an identifier token too long to encode on a single header line without corrupting it", nil, nil)
        }
    }

    return nil
}

/* validateCustomHeaderTokens refuses an ASCII custom header token too long for a continuation line: RFC 2047 §5 forbids encoded-words in a structured header the mailer cannot tell apart, and folding would split the token */
func validateCustomHeaderTokens(name string, value string) error {
    if mime.QEncoding.Encode("utf-8", value) != value {
        return nil
    }

    for _, token := range strings.Split(value, " ") {
        if 1+len(token) > maxHardHeaderLineLength {
            return exception.NewError(
                "mailer header has a token too long for a single header line",
                map[string]any{"header": internal.BoundDiagnosticText(name), "tokenBytes": len(token), "limitBytes": maxHardHeaderLineLength - 1},
                nil,
            )
        }
    }

    return nil
}

/* folding would corrupt a Content-ID, so one too long for a continuation line is refused */
func validateInlineContentId(contentId string) error {
    for _, runeValue := range contentId {
        if ' ' == runeValue || '\t' == runeValue || '\r' == runeValue || '\n' == runeValue || runeValue < 0x20 || 0x7F == runeValue {
            return exception.NewError("mailer inline attachment Content-ID contains whitespace or a control character; a Content-ID must be a single msg-id token", nil, nil)
        }

        /* the msg-id grammar is printable ascii, and Content-ID is written unencoded */
        if 0x7E < runeValue {
            return exception.NewError("mailer inline attachment Content-ID contains a character outside printable ascii; a Content-ID is written unencoded", nil, nil)
        }
    }

    /* angle brackets are valid only as one matched leading and trailing pair, so a value such as <>x is refused rather than bracketed into a malformed Content-ID */
    unbracketed := contentId
    if true == strings.HasPrefix(unbracketed, "<") && true == strings.HasSuffix(unbracketed, ">") && 2 <= len(unbracketed) {
        unbracketed = unbracketed[1 : len(unbracketed)-1]
    }
    if "" == unbracketed || true == strings.ContainsAny(unbracketed, "<>") {
        return exception.NewError("mailer inline attachment Content-ID is empty or contains an unmatched or embedded angle bracket; a Content-ID must be a single msg-id token", nil, nil)
    }

    if 1+len(bracketContentId(contentId)) > maxHardHeaderLineLength {
        return exception.NewError("mailer inline attachment Content-ID is too long to encode on a single header line without corrupting the identifier", nil, nil)
    }

    return nil
}

/* Content-ID values are msg-id tokens and must be wrapped in angle brackets; a caller-supplied value that already carries them is left untouched */
func bracketContentId(contentId string) string {
    bracketed := contentId

    if false == strings.HasPrefix(bracketed, "<") {
        bracketed = "<" + bracketed
    }

    if false == strings.HasSuffix(bracketed, ">") {
        bracketed = bracketed + ">"
    }

    return bracketed
}

/* dispositionHeaderLine omits the filename parameter when the name is empty, or empty once the characters a quoted name cannot carry are dropped, since some clients render filename="" as a blank name */
func dispositionHeaderLine(disposition string, filename string) string {
    if "" == filename || (true == isPrintableAscii(filename) && "" == filenameSanitizer.Replace(filename)) {
        return "Content-Disposition: " + disposition
    }

    plain := "Content-Disposition: " + disposition + "; " + filenameParameter(filename)
    if len(plain) <= maxHardHeaderLineLength {
        return plain
    }

    return foldDispositionFilename(disposition, filename)
}

func foldDispositionFilename(disposition string, filename string) string {
    encoded := encodeRfc2231(filename)

    var builder strings.Builder
    builder.WriteString("Content-Disposition: " + disposition + ";")

    segmentIndex := 0
    remaining := encoded
    for {
        prefix := " filename*" + strconv.Itoa(segmentIndex) + "*="
        if 0 == segmentIndex {
            prefix = prefix + "UTF-8''"
        }

        budget := maxHeaderLineLength - len(prefix) - 1
        if budget < 1 {
            budget = 1
        }

        cut := budget
        if cut > len(remaining) {
            cut = len(remaining)
        }

        for 0 < cut && true == splitsPercentTriplet(remaining, cut) {
            cut--
        }
        if 0 == cut {
            cut = len(remaining)
        }

        chunk := remaining[:cut]
        remaining = remaining[cut:]

        builder.WriteString(lineBreak)
        builder.WriteString(prefix)
        builder.WriteString(chunk)
        if "" != remaining {
            builder.WriteString(";")
        }

        segmentIndex = segmentIndex + 1
        if "" == remaining {
            break
        }
    }

    return builder.String()
}

func splitsPercentTriplet(value string, offset int) bool {
    if 1 <= offset && '%' == value[offset-1] {
        return true
    }

    if 2 <= offset && '%' == value[offset-2] {
        return true
    }

    return false
}

func encodeQuotedPrintable(body string) string {
    var encoded strings.Builder

    writer := quotedprintable.NewWriter(&encoded)
    writer.Write([]byte(body))
    writer.Close()

    return encoded.String()
}

func encodeBase64Lines(content []byte) string {
    encoded := base64.StdEncoding.EncodeToString(content)

    var wrapped strings.Builder
    for 76 < len(encoded) {
        wrapped.WriteString(encoded[:76])
        wrapped.WriteString(lineBreak)
        encoded = encoded[76:]
    }
    wrapped.WriteString(encoded)

    return wrapped.String()
}

func filenameParameter(filename string) string {
    if true == isPrintableAscii(filename) {
        return "filename=\"" + filenameSanitizer.Replace(filename) + "\""
    }

    return "filename*=UTF-8''" + encodeRfc2231(filename)
}

func isPrintableAscii(value string) bool {
    for index := 0; index < len(value); index++ {
        if value[index] < 0x20 || value[index] > 0x7E {
            return false
        }
    }

    return true
}

func encodeRfc2231(value string) string {
    var builder strings.Builder

    for index := 0; index < len(value); index++ {
        character := value[index]
        if true == isAttributeChar(character) {
            builder.WriteByte(character)

            continue
        }

        builder.WriteByte('%')
        builder.WriteString(strings.ToUpper(hex.EncodeToString([]byte{character})))
    }

    return builder.String()
}

func isAttributeChar(character byte) bool {
    switch {
    case character >= 'A' && character <= 'Z':
        return true
    case character >= 'a' && character <= 'z':
        return true
    case character >= '0' && character <= '9':
        return true
    default:
        return strings.IndexByte("!#$&+-.^_`|~", character) >= 0
    }
}

func newBoundary() string {
    buffer := make([]byte, 16)

    _, readErr := rand.Read(buffer)
    if nil != readErr {
        exception.Panic(exception.NewError("could not generate a mime boundary", nil, readErr))
    }

    return "melody-" + hex.EncodeToString(buffer)
}

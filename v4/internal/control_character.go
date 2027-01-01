package internal

import (
    "bytes"
    "strings"
    "unicode/utf8"
)

/* EscapeControlCharacters replaces every control character with its visible escape. */
func EscapeControlCharacters(value string) string {
    return escapeControlCharacters(value, false, false)
}

/* EscapeControlCharactersKeepingNewlines is EscapeControlCharacters with a newline kept as a real line break, for consumers that render multi-line values. */
func EscapeControlCharactersKeepingNewlines(value string) string {
    return escapeControlCharacters(value, true, false)
}

/* EscapeDiagnosticText is EscapeControlCharacters that also escapes the invisible runes that reorder or hide text. */
func EscapeDiagnosticText(value string) string {
    return escapeControlCharacters(value, false, true)
}

func escapeControlCharacters(value string, keepNewline bool, escapeInvisible bool) string {
    if false == containsControlCharacter(value, keepNewline, escapeInvisible) {
        return value
    }

    var builder strings.Builder
    builder.Grow(len(value) + 8)

    for index := 0; index < len(value); {
        currentRune, width := utf8.DecodeRuneInString(value[index:])

        if true == isInvalidByte(currentRune, width) {
            writeInvalidByteSpelling(&builder, value[index])
            index++

            continue
        }

        index += width

        if false == isEscapedRune(currentRune, keepNewline, escapeInvisible) {
            builder.WriteRune(currentRune)

            continue
        }

        writeControlRuneSpelling(&builder, currentRune)
    }

    return builder.String()
}

func containsControlCharacter(value string, keepNewline bool, escapeInvisible bool) bool {
    for index := 0; index < len(value); {
        currentRune, width := utf8.DecodeRuneInString(value[index:])

        if true == isInvalidByte(currentRune, width) || true == isEscapedRune(currentRune, keepNewline, escapeInvisible) {
            return true
        }

        index += width
    }

    return false
}

func isInvalidByte(currentRune rune, width int) bool {
    return utf8.RuneError == currentRune && 1 == width
}

const hexDigits = "0123456789abcdef"

func writeHexByte(builder *strings.Builder, value byte) {
    builder.WriteByte(hexDigits[value>>4])
    builder.WriteByte(hexDigits[value&0x0f])
}

func writeInvalidByteSpelling(builder *strings.Builder, invalidByte byte) {
    builder.WriteString(`\x`)
    writeHexByte(builder, invalidByte)
}

const lineSeparatorRune rune = 0x2028

const paragraphSeparatorRune rune = 0x2029

func isEscapedRune(currentRune rune, keepNewline bool, escapeInvisible bool) bool {
    if true == isEscapedControlRune(currentRune, keepNewline) {
        return true
    }

    return true == escapeInvisible && true == isInvisibleRune(currentRune)
}

func isEscapedControlRune(currentRune rune, keepNewline bool) bool {
    if '\n' == currentRune {
        return false == keepNewline
    }

    if 0x20 > currentRune || 0x7f == currentRune {
        return true
    }

    /* the C1 block: a terminal acts on these like the ESC sequences they abbreviate, and U+0085 ends a record for a Unicode line splitter */
    if 0x80 <= currentRune && 0x9f >= currentRune {
        return true
    }

    /* the only runes outside the control blocks that a Unicode line splitter reads as a record boundary */
    return lineSeparatorRune == currentRune || paragraphSeparatorRune == currentRune
}

/* isInvisibleRune reports the runes EscapeDiagnosticText adds to the control set: the zero-width space, joiners and marks U+200B–200F, the bidirectional embeddings and overrides U+202A–202E and the isolates U+2066–2069. */
func isInvisibleRune(currentRune rune) bool {
    return (0x200b <= currentRune && 0x200f >= currentRune) || (0x202a <= currentRune && 0x202e >= currentRune) || (0x2066 <= currentRune && 0x2069 >= currentRune)
}

func writeControlRuneSpelling(builder *strings.Builder, currentRune rune) {
    switch currentRune {
    case '\n':
        builder.WriteString(`\n`)

        return
    case '\r':
        builder.WriteString(`\r`)

        return
    case '\t':
        builder.WriteString(`\t`)

        return
    }

    /* \xNN holds one byte, so a larger rune takes \uNNNN */
    if 0xff < currentRune {
        builder.WriteString(`\u`)
        writeHexByte(builder, byte(currentRune>>8))
        writeHexByte(builder, byte(currentRune))

        return
    }

    builder.WriteString(`\x`)
    writeHexByte(builder, byte(currentRune))
}

/* EscapeJsonDiagnosticText escapes the C1 block and the invisible runes of a marshalled journal record as json escapes, which the encoder writes only inside strings, so the document stays valid. */
func EscapeJsonDiagnosticText(document []byte) []byte {
    escaped := EscapeJsonC1Block(document)
    /* every invisible rune is encoded under the lead bytes e2 80 or e2 81, so a record without them is answered without a decode or a copy */
    if false == bytes.Contains(escaped, invisibleRuneLeadU2000) && false == bytes.Contains(escaped, invisibleRuneLeadU2040) {
        return escaped
    }

    /* matched on the encoded bytes, so one invalid byte elsewhere in the record (a json.Marshaler's output is not validated) leaves no rune raw */
    escapedRunes := make([]byte, 0, len(escaped)+16)
    changed := false

    for index := 0; index < len(escaped); index++ {
        if index+2 < len(escaped) && 0xe2 == escaped[index] {
            if currentRune := rune(escaped[index]&0x0f)<<12 | rune(escaped[index+1]&0x3f)<<6 | rune(escaped[index+2]&0x3f); 0x80 == escaped[index+1]&0xc0 && 0x80 == escaped[index+2]&0xc0 && true == isInvisibleRune(currentRune) {
                escapedRunes = append(escapedRunes, '\\', 'u', hexDigits[currentRune>>12], hexDigits[(currentRune>>8)&0x0f], hexDigits[(currentRune>>4)&0x0f], hexDigits[currentRune&0x0f])
                index = index + 2
                changed = true

                continue
            }
        }

        escapedRunes = append(escapedRunes, escaped[index])
    }

    if false == changed {
        return escaped
    }

    return escapedRunes
}

var (
    invisibleRuneLeadU2000 = []byte{0xe2, 0x80}
    invisibleRuneLeadU2040 = []byte{0xe2, 0x81}
)

const c1LeadByte byte = 0xc2

/* EscapeJsonC1Block rewrites every C1 rune of an encoded json document as its \u00NN escape. */
func EscapeJsonC1Block(document []byte) []byte {
    if false == containsJsonC1Rune(document) {
        return document
    }

    escaped := make([]byte, 0, len(document)+8)

    for index := 0; index < len(document); index++ {
        if true == isJsonC1RuneAt(document, index) {
            escaped = append(escaped, '\\', 'u', '0', '0', hexDigits[document[index+1]>>4], hexDigits[document[index+1]&0x0f])
            index++

            continue
        }

        escaped = append(escaped, document[index])
    }

    return escaped
}

func containsJsonC1Rune(document []byte) bool {
    for index := 0; index < len(document); index++ {
        if true == isJsonC1RuneAt(document, index) {
            return true
        }
    }

    return false
}

func isJsonC1RuneAt(document []byte, index int) bool {
    if c1LeadByte != document[index] || index+1 >= len(document) {
        return false
    }

    return 0x80 <= document[index+1] && 0x9f >= document[index+1]
}

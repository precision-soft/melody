package audit

import "strings"

/*
The parser below is a port of github.com/uptrace/bun internal/tagparser, distributed under this license:

Copyright (c) 2021 Vladimir Mihailenco. All rights reserved.

Redistribution and use in source and binary forms, with or without
modification, are permitted provided that the following conditions are
met:

   * Redistributions of source code must retain the above copyright
notice, this list of conditions and the following disclaimer.
   * Redistributions in binary form must reproduce the above
copyright notice, this list of conditions and the following disclaimer
in the documentation and/or other materials provided with the
distribution.

THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS
"AS IS" AND ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT
LIMITED TO, THE IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS FOR
A PARTICULAR PURPOSE ARE DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT
OWNER OR CONTRIBUTORS BE LIABLE FOR ANY DIRECT, INDIRECT, INCIDENTAL,
SPECIAL, EXEMPLARY, OR CONSEQUENTIAL DAMAGES (INCLUDING, BUT NOT
LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR SERVICES; LOSS OF USE,
DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER CAUSED AND ON ANY
THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY, OR TORT
(INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE
OF THIS SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.
*/

func parseBunTag(text string) bunTag {
    if "" == text {
        return bunTag{}
    }

    parser := &bunTagParser{text: text}
    parser.parse()

    return parser.tag
}

type bunTagParser struct {
    text     string
    position int
    tag      bunTag
    seenName bool
}

func (instance *bunTagParser) parse() {
    for true == instance.valid() {
        instance.parseKeyValue()
        if ',' == instance.peek() {
            instance.position++
        }
    }
}

func (instance *bunTagParser) parseKeyValue() {
    start := instance.position

    for true == instance.valid() {
        switch instance.read() {
        case ',':
            instance.setName(instance.text[start : instance.position-1])
            return
        case ':':
            key := instance.text[start : instance.position-1]
            instance.addOption(key, instance.parseValue())
            return
        case '"':
            instance.setName(instance.parseQuotedValue())
            return
        }
    }

    instance.setName(instance.text[start:instance.position])
}

func (instance *bunTagParser) parseValue() string {
    start := instance.position

    for true == instance.valid() {
        switch instance.read() {
        case '"':
            return instance.parseQuotedValue()
        case ',':
            return instance.text[start : instance.position-1]
        case '(':
            instance.skipPairs('(', ')')
        }
    }

    if start == instance.position {
        return ""
    }

    return instance.text[start:instance.position]
}

func (instance *bunTagParser) parseQuotedValue() string {
    if closing := strings.IndexByte(instance.text[instance.position:], '"'); 0 <= closing && '\\' != instance.text[instance.position+closing-1] {
        value := instance.text[instance.position : instance.position+closing]
        instance.position += closing + 1

        return value
    }

    value := make([]byte, 0, 16)

    for true == instance.valid() {
        switch character := instance.read(); character {
        case '\\':
            value = append(value, instance.read())
        case '"':
            return string(value)
        default:
            value = append(value, character)
        }
    }

    return ""
}

func (instance *bunTagParser) skipPairs(start byte, end byte) {
    level := 0

    for true == instance.valid() {
        switch instance.read() {
        case '"':
            instance.parseQuotedValue()
        case start:
            level++
        case end:
            if 0 == level {
                return
            }
            level--
        }
    }
}

func (instance *bunTagParser) setName(name string) {
    if true == instance.seenName {
        instance.addOption(name, "")

        return
    }

    instance.seenName = true
    instance.tag.name = name
}

func (instance *bunTagParser) addOption(key string, value string) {
    instance.seenName = true
    if "" == key {
        return
    }

    if nil == instance.tag.options {
        instance.tag.options = map[string][]string{}
    }

    instance.tag.options[key] = append(instance.tag.options[key], value)
}

func (instance *bunTagParser) valid() bool {
    return instance.position < len(instance.text)
}

func (instance *bunTagParser) read() byte {
    if false == instance.valid() {
        return 0
    }

    character := instance.text[instance.position]
    instance.position++

    return character
}

func (instance *bunTagParser) peek() byte {
    if false == instance.valid() {
        return 0
    }

    return instance.text[instance.position]
}

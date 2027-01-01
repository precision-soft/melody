package translation

import (
    "bytes"
    "context"
    "encoding/json"
    "errors"
    "io"
    "os"
    "path/filepath"
    "sort"
    "strings"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    translationcontract "github.com/precision-soft/melody/v4/translation/contract"
)

/* JsonDirectoryLoaderConfig is empty; it keeps the constructor open to a later option. */
type JsonDirectoryLoaderConfig struct{}

func NewJsonDirectoryLoader(directory string, config JsonDirectoryLoaderConfig) *JsonDirectoryLoader {
    return &JsonDirectoryLoader{
        directory: directory,
    }
}

type JsonDirectoryLoader struct {
    directory string
}

/* Load reads every <domain>.<locale>.json of the directory under the runtime's context, which is judged before the directory is read and before each file, so a done context answers its error and no catalog. */
func (instance *JsonDirectoryLoader) Load(runtimeInstance containercontract.Runtime, options translationcontract.LoadOptions) ([]translationcontract.Catalog, error) {
    if nilErr := containercontract.RefuseNilRuntime(runtimeInstance, "translation.JsonDirectoryLoader.Load"); nil != nilErr {
        return nil, nilErr
    }

    ctx := runtimeInstance.Context()

    if contextErr := instance.refuseDoneContext(ctx); nil != contextErr {
        return nil, contextErr
    }

    entries, readErr := os.ReadDir(instance.directory)
    if nil != readErr {
        return nil, exception.NewError(
            "could not read the translations directory",
            map[string]any{"directory": instance.directory},
            readErr,
        )
    }

    catalogsByLocale := make(map[string]*MapCatalog)
    fileByLocale := make(map[string]string)

    for _, entry := range entries {
        if true == entry.IsDir() {
            continue
        }

        name := entry.Name()
        /* the suffix in any case, so a catalog spelled .JSON is refused below rather than skipped with its messages */
        if false == strings.HasSuffix(strings.ToLower(name), ".json") {
            continue
        }

        domain, locale, ok := parseCatalogFileName(name)
        if false == ok {
            /* a hard error, not a skip: a file not named <domain>.<locale>.json is almost always a typo, and skipping it would leave Translate answering raw message ids with nothing pointing at the file */
            return nil, exception.NewError(
                "translation file name does not match <domain>.<locale>.json",
                map[string]any{"file": name, "directory": instance.directory},
                nil,
            )
        }

        if contextErr := instance.refuseDoneContext(ctx); nil != contextErr {
            return nil, contextErr
        }

        payload, fileErr := os.ReadFile(filepath.Join(instance.directory, name))
        if nil != fileErr {
            return nil, exception.NewError(
                "could not read the translation file",
                map[string]any{"file": name, "directory": instance.directory},
                fileErr,
            )
        }

        messages, unmarshalErr := decodeCatalogMessages(payload)

        /* encoding/json keeps the last of two equal keys silently, which would drop a message nobody sees go */
        var repeatedErr *repeatedCatalogMessageIdError
        if true == errors.As(unmarshalErr, &repeatedErr) {
            return nil, exception.NewError(
                "translation file repeats a message id",
                map[string]any{"file": name, "directory": instance.directory, "messageId": repeatedErr.messageId},
                nil,
            )
        }

        var nullErr *nullCatalogMessageError
        if true == errors.As(unmarshalErr, &nullErr) {
            return nil, exception.NewError(
                "translation file holds a null message",
                map[string]any{"file": name, "directory": instance.directory, "messageId": nullErr.messageId},
                nil,
            )
        }

        if nil != unmarshalErr {
            return nil, exception.NewError(
                "could not parse the translation file",
                map[string]any{"file": name, "directory": instance.directory},
                unmarshalErr,
            )
        }

        /* the manager matches locales in BCP 47 case, so two files spelling one locale differently are refused here, where both files can be named */
        canonical := canonicalLocale(locale)
        catalog, exists := catalogsByLocale[canonical]
        if true == exists && catalog.Locale() != locale {
            return nil, exception.NewError(
                "translation files spell one locale two ways",
                map[string]any{"file": name, "otherFile": fileByLocale[canonical], "directory": instance.directory},
                nil,
            )
        }

        if false == exists {
            catalog = NewMapCatalog(locale)
            catalogsByLocale[canonical] = catalog
            fileByLocale[canonical] = name
        }

        messageIds := make([]string, 0, len(messages))
        for messageId := range messages {
            messageIds = append(messageIds, messageId)
        }
        sort.Strings(messageIds)

        for _, messageId := range messageIds {
            if defect := findPatternDefect([]rune(messages[messageId]), 0); nil != defect {
                context := malformedPatternContext(locale, domain, messageId, defect)
                context["file"] = name
                context["directory"] = instance.directory

                return nil, exception.NewError("translation message pattern is malformed", context, nil)
            }
        }

        for messageId, message := range messages {
            catalog.addValidated(domainOrDefault(domain), messageId, message)
        }
    }

    locales := make([]string, 0, len(catalogsByLocale))
    for canonical := range catalogsByLocale {
        locales = append(locales, canonical)
    }
    sort.Strings(locales)

    catalogs := make([]translationcontract.Catalog, 0, len(locales))
    for _, canonical := range locales {
        catalogs = append(catalogs, catalogsByLocale[canonical])
    }

    return catalogs, nil
}

func parseCatalogFileName(name string) (string, string, bool) {
    if false == strings.HasSuffix(name, ".json") {
        return "", "", false
    }

    base := strings.TrimSuffix(name, ".json")

    lastDot := strings.LastIndexByte(base, '.')
    if -1 == lastDot {
        return "", "", false
    }

    domain := base[:lastDot]
    locale := base[lastDot+1:]
    if "" == domain || "" == locale {
        return "", "", false
    }

    return domain, locale, true
}

var _ translationcontract.Loader = (*JsonDirectoryLoader)(nil)

func (instance *JsonDirectoryLoader) refuseDoneContext(ctx context.Context) error {
    if contextErr := ctx.Err(); nil != contextErr {
        return exception.NewError(
            "the translations load was cancelled",
            map[string]any{"directory": instance.directory},
            contextErr,
        )
    }

    return nil
}

var errCatalogDocumentNotAnObject = errors.New("a translation file holds one json object of message ids to messages")

/* decodeCatalogMessages reads the one object a catalog file holds token by token, so a repeated message id is seen and a null or any other document is refused rather than registered as an empty catalog */
type repeatedCatalogMessageIdError struct {
    messageId string
}

func (instance *repeatedCatalogMessageIdError) Error() string {
    return "the translation file repeats a message id"
}

type nullCatalogMessageError struct {
    messageId string
}

func (instance *nullCatalogMessageError) Error() string {
    return "the translation file holds a null message"
}

func decodeCatalogMessages(payload []byte) (map[string]string, error) {
    decoder := json.NewDecoder(bytes.NewReader(payload))

    openToken, tokenErr := decoder.Token()
    if nil != tokenErr {
        return nil, tokenErr
    }

    if delimiter, isDelimiter := openToken.(json.Delim); false == isDelimiter || '{' != delimiter {
        return nil, errCatalogDocumentNotAnObject
    }

    messages := make(map[string]string)
    for true == decoder.More() {
        keyToken, keyErr := decoder.Token()
        if nil != keyErr {
            return nil, keyErr
        }

        messageId, _ := keyToken.(string)

        /* decoded through a pointer, since a json null leaves a string as it was and would register an empty message */
        var message *string
        if decodeErr := decoder.Decode(&message); nil != decodeErr {
            return nil, decodeErr
        }

        if nil == message {
            return nil, &nullCatalogMessageError{messageId: messageId}
        }

        if _, repeated := messages[messageId]; true == repeated {
            return nil, &repeatedCatalogMessageIdError{messageId: messageId}
        }

        messages[messageId] = *message
    }

    if _, closeErr := decoder.Token(); nil != closeErr {
        return nil, closeErr
    }

    if _, trailingErr := decoder.Token(); io.EOF != trailingErr {
        return nil, errCatalogDocumentNotAnObject
    }

    return messages, nil
}

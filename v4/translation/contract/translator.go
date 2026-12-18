package contract

/* Translator renders a message of its catalogs; see .documentation/package/TRANSLATION.md. */
type Translator interface {
    Translate(messageId string, options TranslateOptions) (string, error)

    HasMessage(messageId string, options TranslateOptions) bool
}

/* TranslateOptions is the zero value for no parameter, the default domain and the translator's default locale chain. */
type TranslateOptions struct {
    Parameters map[string]any
    Domain     string
    Locale     string
}

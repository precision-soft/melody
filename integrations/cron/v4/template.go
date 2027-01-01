package cron

/* Template renders the entries of one destination in a dialect; see the README. */
type Template interface {
    Name() string
    Render(entries []Entry, options RenderOptions) (string, error)
    OwnershipMarker(applicationName string) string
    RendersUserColumn() bool
}

func BuiltinTemplates() []Template {
    return []Template{
        defaultCrontabTemplate,
        defaultCrontabNoUserTemplate,
        defaultK8sTemplate,
    }
}

func Render(entries []Entry, options RenderOptions) (string, error) {
    return defaultCrontabTemplate.Render(entries, options)
}

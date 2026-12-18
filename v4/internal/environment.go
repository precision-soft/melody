package internal

/* SupportedEnvironments are the kernel environments the configuration admits, read by its check and by the middleware pipeline, which does not import the configuration. */
func SupportedEnvironments() []string {
    return []string{"dev", "prod"}
}

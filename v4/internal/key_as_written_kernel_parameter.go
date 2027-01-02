package internal

/* KeyAsWrittenKernelParameters are the kernel parameters that hold their key as written while the application runs on a value resolved elsewhere, empty where the key is unset, each mapped to the door to the value the application runs on; the config package pins every name to its own constant */
var KeyAsWrittenKernelParameters = map[string]string{
    "kernel.namespace":                     "Kernel().Namespace() or config.NamespaceFromRuntime(runtimeInstance)",
    "kernel.http.public_url":               "Http().PublicUrl()",
    "kernel.http.shutdown_timeout":         "ApplicationConfig.HttpServer.ShutdownTimeout, which the key overrides",
    "kernel.teardown_timeout":              "ApplicationConfig.TeardownTimeout, which the key overrides",
    "kernel.scope_teardown_timeout":        "ApplicationConfig.ScopeTeardownTimeout, which the key overrides",
    "kernel.container_creation_waiters":    "ApplicationConfig.ContainerCreationWaiters, which the key overrides",
    "kernel.container_teardown_sequential": "ApplicationConfig.ContainerTeardownSequential, which the key overrides",
    "kernel.http.read_timeout":             "ApplicationConfig.HttpServer.ReadTimeout, which the key overrides",
    "kernel.http.read_header_timeout":      "ApplicationConfig.HttpServer.ReadHeaderTimeout, which the key overrides",
    "kernel.http.write_timeout":            "ApplicationConfig.HttpServer.WriteTimeout, which the key overrides",
    "kernel.http.idle_timeout":             "ApplicationConfig.HttpServer.IdleTimeout, which the key overrides",
    "kernel.http.max_header_bytes":         "ApplicationConfig.HttpServer.MaxHeaderBytes, which the key overrides",
    "kernel.http.unavailable_retry_after":  "ApplicationConfig.HttpKernel.UnavailableRetryAfter, which the key overrides",
    "kernel.http.session_empty_on_outage":  "ApplicationConfig.HttpKernel.SessionPolicy.EmptyOnOutage, which the key overrides",
    "kernel.http.session_cookie_secure":    "ApplicationConfig.HttpKernel.SessionCookiePolicy.Secure, which the key overrides",
    "kernel.http.session_cookie_domain":    "ApplicationConfig.HttpKernel.SessionCookiePolicy.Domain, which the key overrides",
    "kernel.http.trusted_proxies":          "http.RequestForwardedHeadersPolicy(request)",
    "kernel.http.session_touch_interval":   "Http().SessionTouchInterval()",
    "kernel.http.session_max_ttl":          "Http().SessionMaxTtl()",
    "kernel.secret":                        "Kernel().Secret(), the secret drawn per process where the key is missing",
}

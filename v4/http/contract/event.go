package contract

/* EventHttpRequestProfile is dispatched once per request the profiler measures, from the kernel.response listener before the response is written, so the profile's duration leaves out the write */
const (
    EventHttpRequestProfile = "http.request.profile"
)

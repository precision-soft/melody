# MAILER

The [`mailer`](../../mailer) package sends email through a pluggable transport. It ships a dependency-free SMTP transport built on the standard library and an in-memory transport for tests.

## Scope

Mailing is opt-in. Userland builds a `Mailer` over a `Transport` and registers it under [`ServiceMailer`](../../mailer/service_resolver.go). The package builds RFC 5322 / MIME messages and sends them; provider-specific transports (for example a hosted email API) can implement the same [`Transport`](../../mailer/contract/mailer.go) contract as integrations.

## Subpackages

- [`mailer/contract`](../../mailer/contract)\
  Public contracts for the mailer, transport, message, and address types.

## Responsibilities

- Define the abstraction:
    - [`Mailer`](../../mailer/contract/mailer.go), [`Transport`](../../mailer/contract/mailer.go)
    - [`Message`](../../mailer/contract/mailer.go), [`Address`](../../mailer/contract/mailer.go)
- Orchestrate sending with validation:
    - [`Manager`](../../mailer/manager.go), [`NewManager`](../../mailer/manager.go)
- Render and transport messages:
    - [`RenderMessage`](../../mailer/message.go) (RFC 5322 headers; quoted-printable bodies; `multipart/alternative` for text+HTML, `multipart/related` for inline images, `multipart/mixed` when regular attachments are present)
    - [`SmtpTransport`](../../mailer/smtp_transport.go), [`NewSmtpTransport`](../../mailer/smtp_transport.go)
    - [`InMemoryTransport`](../../mailer/in_memory_transport.go), [`NewInMemoryTransport`](../../mailer/in_memory_transport.go)
    - [`LogTransport`](../../mailer/log_transport.go), [`NewLogTransport`](../../mailer/log_transport.go)
- Provide container resolver helpers:
    - [`ServiceMailer`](../../mailer/service_resolver.go)
    - [`MailerMustFromResolver`](../../mailer/service_resolver.go)

## Message rendering

[`RenderMessage`](../../mailer/message.go) writes standard headers (`From`, `To`, `Cc`, `Reply-To`, `Subject`, `Date`, `MIME-Version`, and a `Message-ID` generated from the sender's domain unless the caller's `Headers` carry one with a value; a blank one is replaced by the generated id, and the header set under two spellings, `Message-ID` and `message-id`, is refused naming it) plus any custom `Headers`, then a body chosen from the populated fields:

- both `Text` and `Html` → `multipart/alternative` with a `text/plain` and a `text/html` part;
- only `Html` → `text/html`;
- otherwise → `text/plain` (a message of attachments only, with neither text nor html, carries no body part).

Text bodies are `quoted-printable` encoded so every output line stays within the SMTP 998-character limit and 8-bit UTF-8 is transported safely. Attachments are partitioned by their `ContentId`: an attachment with a non-empty `ContentId` is **inline** and an attachment without one is a **regular** file. When regular attachments are present the whole message is wrapped in `multipart/mixed` — the body entity above, when the message has one, is the first part, and each regular attachment follows as a `base64`-encoded part with a `Content-Disposition: attachment` header. A forwarded mail is attached as `application/octet-stream` with an `.eml` name: RFC 2046 forbids `base64` for `message/rfc822`, so a client may not open one sent under that type. When any inline attachment is present, the body entity and the inline parts are grouped into a `multipart/related` entity (each inline part carries `Content-ID: <id>` and `Content-Disposition: inline`, so an HTML body can reference it as `<img
src="cid:id">`); that related entity is the whole message when there are no regular attachments, or the first part of the `multipart/mixed` wrapper when regular attachments coexist. A `ContentId` supplied without angle brackets is wrapped automatically; a `ContentId` that is empty or carries an unmatched or embedded angle bracket, one containing whitespace, a control character, a character outside printable ascii or an invalid byte, or one too long to fit on a single 998-octet header line, is rejected (a Content-ID is a single msg-id token that those would corrupt).

Custom `Headers` whose name collides with a header the renderer emits itself (`Content-Type`, `MIME-Version`, `Content-Transfer-Encoding`, `Content-Disposition`, `From`, `To`, `Cc`, `Bcc`, `Reply-To`, `Subject`, `Date`) are refused, naming the header, so a caller cannot duplicate or override the structural headers; a header set under two spellings, `X-Campaign` and `x-campaign`, is refused naming both, and the custom headers are written in the order of their names, so a message renders to the same bytes every time. `RenderMessage` refuses an address that is not a bare addr-spec, as the manager and the smtp transport do, so `a@b.c>, <x@y.z` cannot add a recipient to a header. An address holding a character outside printable ascii or an invalid byte, a non-ascii local part or an internationalized domain, is refused too (`outside printable ascii`): the mailer negotiates no `SMTPUTF8` and writes the address unencoded into the headers and the smtp envelope, so write an internationalized
domain in its punycode form, `jorg@xn--mller-kva.de`; a display name in `Name` is encoded and may hold any text. An address entry whose `Email` is empty is skipped, and a `To` or `Cc` holding only such entries writes no header line.

`Bcc` recipients are included in the SMTP envelope but never written to headers.

## Usage

```go
transport := mailer.NewSmtpTransport("localhost:1025", mailer.SmtpConfig{
    /* a mail catcher on this machine offers no STARTTLS; leave it out for a real relay */
    AllowPlaintext: true,
})

mailerInstance := mailer.NewManager(transport, mailer.ManagerConfig{})

receipt, sendErr := mailerInstance.Send(runtimeInstance, mailercontract.Message{
    From:    mailercontract.Address{Name: "Shop", Email: "shop@example.com"},
    To:      []mailercontract.Address{{Email: "ada@example.com"}},
    Subject: "Welcome",
    Text:    "Welcome to the shop!",
    Html:    "<p>Welcome to the shop!</p>",
})
```

For tests, swap in [`InMemoryTransport`](../../mailer/in_memory_transport.go) and assert on `Sent()`; it and [`LogTransport`](../../mailer/log_transport.go) render each message as the SMTP transport does and refuse, with its error, one it would refuse before its dial, so a test passes only with a message SMTP would send. The example application wires its mailer in [`config/mailer.go`](../../.example/config/mailer.go) and sends its welcome email through it from a message handler, `example:welcome:resend` sending it again ([`cli/welcome_resend_command.go`](../../.example/cli/welcome_resend_command.go)); it defaults to [`LogTransport`](../../mailer/log_transport.go) — the dev environment ships no SMTP server — and switches to an SMTP-backed mailer only when `SMTP_ADDRESS` is set.

## Configuration

The address is [`NewSmtpTransport`](../../mailer/smtp_transport.go)'s first argument, written `host:port`, the form the dial reads: an empty address, a padded one, one without a host or a port, and one whose port the dial cannot read are refused first, naming the `address` argument, so an empty address is refused by itself rather than by a derived timeout. `SmtpConfig` exposes three timeout tunables, each a `bound.Duration` resolved once in [`NewSmtpTransport`](../../mailer/smtp_transport.go): a field left out takes the default below, a value under 1ms or unlimited is refused naming the field.

| Field                    | Bounds                                                                                                                                                                                                             | Default when left out                                   |
|--------------------------|--------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------|---------------------------------------------------------|
| `DialTimeout`            | the TCP connect, the TLS handshake and the server's opening greeting                                                                                                                                               | `30s`                                                   |
| `Timeout`                | every step of the session after the greeting — hello, auth, `MAIL`/`RCPT`/`DATA`, each chunk of the payload write, `QUIT` — as a per-step deadline re-armed before each step (so a large message is not penalised) | the resolved `DialTimeout`                              |
| `DataTerminationTimeout` | the server's acknowledgment of the message-ending dot, which a scanning relay routinely delays far beyond any other reply (RFC 5321 allows ten minutes)                                                            | `4 ×` the resolved `Timeout`, raised to a floor of `2m` |

Because the deadline is re-armed per step and per payload chunk, `Timeout` measures *progress*, not total transfer time: a slow-but-alive link completes regardless of message size, while a stalled peer still fails within one `Timeout`.

## Footguns & caveats

- Mailing is opt-in and userland-wired; the framework registers no default mailer.
- [`NewSmtpTransport`](../../mailer/smtp_transport.go) issues `STARTTLS` when the server advertises it and authenticates when a username is set — failing CLOSED when the server does not advertise `AUTH` while credentials are configured, so the configured identity can never go quietly unused on an anonymous submission. `SmtpConfig` exposes fail-closed controls: by default the send is aborted when TLS cannot be negotiated, `AllowPlaintext` being the door that sends to a relay without STARTTLS in clear (refused beside `ImplicitTls`), `RequireAuthentication` requires authentication and is refused at construction without a `Username` or a `Password`, naming `SmtpConfig.Username` or `SmtpConfig.Password`, so a deployment whose credentials did not reach it fails at boot instead of sending without them (a `Username` alone already authenticates every send), and a `Password` without a `Username` is refused at construction naming both fields, since no send would authenticate with it,
  `ImplicitTls` dials SMTPS directly (port 465) instead of upgrading via `STARTTLS`, and `TlsConfig` overrides the TLS settings (otherwise the server name is taken from `Host`, falling back to the host in `Address`).
- [`Manager.Send`](../../mailer/manager.go) requires a sender, at least one recipient, and every address's `Email` to be a bare RFC 5322 addr-spec (`bob@example.com`), the display name given in `Name`; bodies and subjects are otherwise unvalidated. The manager and every shipped transport refuse a nil runtime naming the door, and a send the runtime cancels chains the cancellation's cause, `context.Canceled` or `context.DeadlineExceeded`, beside the connection's failure.
- Header names/values and address fields have `CR`/`LF` stripped before they are written, a display name holding one is written as an encoded word, an ascii one has its `"` and `\` escaped, and attachment filenames have them stripped, so untrusted values cannot inject extra header lines or break out of the quoted `filename` parameter.
- A custom header whose value is printable ASCII is written byte for byte, folded at its spaces, whatever the length of a token (a tracking id, a signed `List-Unsubscribe` URL, a JWT): RFC 2047 §5 forbids encoded-words in a structured header, which the mailer cannot tell from an unstructured one, and mail providers do not decode them there. A token longer than 997 octets, which no continuation line carries whole under the 998-octet hard limit, refuses the send naming the header (`mailer header has a token too long for a single header line`). A non-ASCII custom header value is Q-encoded whatever its length, as `Subject` is; `Subject`, an unstructured header, also chunks an indivisible ASCII token over 60 octets into encoded-words.
- **`Message-ID`, `In-Reply-To`, `References` and `Content-ID` are exempt from that chunking and are validated instead.** RFC 2047 §5 forbids encoded-words inside msg-id tokens, so these four headers are emitted intact ([`structuredIdentifierHeaders`](../../mailer/message.go)) — and because folding a single over-long token would hard-split it mid-token and corrupt the identifier, [`validateStructuredIdentifierHeader`](../../mailer/message.go) **returns an error** instead: `<name> header has an identifier token too long to encode on a single header line without corrupting it`. Any control character (including TAB and DEL — only a single space may separate tokens) is likewise an error. So is any character outside printable ascii, and an invalid byte: the header is written unencoded, and the mailer negotiates no `SMTPUTF8`. A long `References` chain therefore fails the send rather than being silently mangled; keep each individual msg-id token at 997 octets or fewer (the 998-octet hard
  line limit less the one leading space a continuation line carries), and note that a very long *chain* is fine because it folds at the spaces between its tokens.

## Userland API

### Contracts (`mailer/contract`)

- [`Mailer`](../../mailer/contract/mailer.go) — `Send(runtime, message) (Receipt, error)`, the transport's receipt, the zero one beside any error
- [`Transport`](../../mailer/contract/mailer.go) — `Send(runtime, message) (Receipt, error)`
- [`Receipt`](../../mailer/contract/mailer.go) — `MessageId`, the identifier the transport gave the message: the smtp transport answers the `Message-ID` it wrote, the caller's own header trimmed when it set one, else the one it minted; the in-memory and log transports build no wire message and answer the zero receipt
- [`Message`](../../mailer/contract/mailer.go)
- [`Address`](../../mailer/contract/mailer.go)
- [`Attachment`](../../mailer/contract/mailer.go) — `Filename`, `ContentType`, `Content`, and `ContentId` (a non-empty `ContentId` embeds the attachment inline for `<img src="cid:...">`)

### Types and constructors (`mailer`)

- [`Manager`](../../mailer/manager.go) — [`NewManager(transport mailercontract.Transport, config ManagerConfig) *Manager`](../../mailer/manager.go); [`ManagerConfig`](../../mailer/manager.go) holds no field yet, so a field it gains later breaks no caller
- [`SmtpTransport`](../../mailer/smtp_transport.go) / [`SmtpConfig`](../../mailer/smtp_transport.go) — [`NewSmtpTransport(address string, config SmtpConfig) *SmtpTransport`](../../mailer/smtp_transport.go); `SmtpConfig.LocalName` is the client name of the hello, `localhost` when left out, a name holding whitespace or a control character refused; `Send` refuses an address that is not a bare addr-spec itself, as the manager does
- [`InMemoryTransport`](../../mailer/in_memory_transport.go) — [`NewInMemoryTransport() *InMemoryTransport`](../../mailer/in_memory_transport.go), [`(*InMemoryTransport).Sent() []mailercontract.Message`](../../mailer/in_memory_transport.go)
- [`LogTransport`](../../mailer/log_transport.go) — [`NewLogTransport(config LogTransportConfig) *LogTransport`](../../mailer/log_transport.go); logs each message's recipients (To, Cc, Bcc), subject, both the text and HTML bodies, and per-attachment metadata (filename, content type, Content-ID, inline flag, byte size — never the raw content) at info level instead of delivering it (development aid); an application running outside `MELODY_ENV=dev` writes the boot warning `mailer.logTransportOutsideDevelopment` when one was built before its run, and once when a provider resolved later builds the first one. `LogTransportConfig.Logger` left out resolves the runtime's logger, and the emergency logger when the runtime has none either, so a message is never dropped behind a successful send; a typed-nil `Logger` panics at construction naming `LogTransportConfig.Logger`.
- [`RenderMessage(message mailercontract.Message) ([]byte, error)`](../../mailer/message.go)

### Container helpers (`mailer`)

- [`const ServiceMailer`](../../mailer/service_resolver.go)
- [`MailerMustFromRuntime(containercontract.Runtime) mailercontract.Mailer`](../../mailer/service_resolver.go)
- [`MailerMustFromResolver(context.Context, containercontract.Resolver) mailercontract.Mailer`](../../mailer/service_resolver.go)

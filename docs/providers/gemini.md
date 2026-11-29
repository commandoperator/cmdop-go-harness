# Gemini Developer API (development preview)

The optional gemini package uses official Google GenAI Go SDK types and
a bounded native REST/SSE integration. The high-level SDK streaming path
in v1.79.1 normalizes JSON numbers; this adapter preserves exact schema
and argument JSON using the standard decoder and the shared maintained
SSE decoder instead. No CMDOP service or Google Cloud account discovery
is required.

```go
model, err := gemini.New(gemini.Config{
    BaseURL: "https://generativelanguage.googleapis.com/v1beta",
    Model: modelID,
    APIKey: apiKey,
    MaxOutputTokens: 1024,
    NativeHistoryScope: "my-account-conversation",
})
// Check err, then supply model as agent.Config.Model.
```

The endpoint includes the API version; specify a bare model ID. The key and
non-secret native-history context label are required. Start a new conversation
and preserve Result.Messages unchanged when continuing. The same trusted
provider account, endpoint, model, and caller-selected context must be used.
The label is a convention, not authentication or integrity protection.
Native metadata is sensitive; do not log it or forward it to other providers.

This subset supports streaming text, direct client functions, ordered
grouped tool results and opaque thought signatures on their original model
parts. When a provider omits a function ID, a local ID correlates the tool
result; no invented ID is sent to Gemini. Results use a JSON object with an
output or error string. The first function call in each response must carry a
signature by default. For a verified compatible older unsigned model, opt in
with AllowUnsignedToolCalls. No signature is fabricated.

The adapter requests one candidate, enforces STOP and a clean end of the
stream, and never automatically retries or continues a response. It rejects
unsupported content including thought text, media, hosted tools, partial
function calls and text after functions. It does not advertise hosted tools.
Usage counts prompt and tool-input tokens as input, candidate and thought
tokens as output when reported; total is the reported total. Missing required
counts mean unknown. No remote conversation state or automatic storage is
provided. The caller is responsible for data handling and authorized tools.
No actual Gemini model compatibility or native macOS/Windows runtime has
been verified. Tests use local synthetic HTTP fixtures only.

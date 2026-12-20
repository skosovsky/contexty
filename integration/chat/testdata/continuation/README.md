# Offline continuation probes

These Go sources use independent consumers so SDK imports never enter chat
or core. Start from the repository root with Go 1.27.5. Use throwaway
directories and local responses only.

```sh
set -eu
export GOWORK=off
root=$PWD
fixtures=$root/integration/chat/testdata/continuation
scratch=$(mktemp -d)
for adapter in gemini openai; do
    mkdir "$scratch/$adapter"
    cd "$scratch/$adapter"
    go mod init example.org/host
    go mod edit -require=github.com/skosovsky/contexty/integration/chat@v0.13.4 \
        -replace="github.com/skosovsky/contexty=$root" \
        -replace="github.com/skosovsky/contexty/integration/chat=$root/integration/chat" \
        -require="github.com/skosovsky/prompty/adapter/$adapter@v0.18.0"
    if [ "$adapter" = gemini ]; then
        cp "$fixtures/profile.go.txt" profile.go
        cp "$fixtures/profile_test.go.txt" profile_test.go
    else
        cp "$fixtures/responses_test.go.txt" responses_test.go
    fi
    go mod tidy
    go list -m all
    go test -race -count=1 -v .
done
```

Gemini v0.18.0 selects genai v1.85.0. Repeat in a fresh Gemini consumer
with `go mod edit -replace=google.golang.org/genai=google.golang.org/genai@v1.84.0`
before tidy for the SDK compatibility check. For v0.17.3 pin both prompty
and the Gemini adapter to that version in a fresh consumer. Point the chat
replacement at a temporary copy of chat with its prompty requirement also
set to v0.17.3. Verify genai v1.72.0 and both prompty versions with go list.
Changing only the adapter leaves a newer prompty selected.

The Responses fixture uses adapter v0.18.0 with openai-go/v4 v4.14.0.
Its archive reader feeds the SDK without network transport. It checks
commentary and final_answer positions and displays only CompletedText.
Neither fixture grants write authority or makes provider calls.

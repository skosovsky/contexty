# Publishing contexty

Check the [v0.14.1 release notice](releases/v0.14.1/NOTICE.md) against the four module tags and the prepared dependency graph before approval.

Follow the [release runbook](release/runbook.md) for prerequisites, verification,
approval and recovery. Use `make release RELEASE_SOURCE=<full-sha>` for breaking
changes. The default Make target runs tests.

The nested paths are adapters/store/postgres, adapters/store/redis and
integration/chat, all under github.com/skosovsky/contexty. Every discovered module
receives a directory-prefixed tag; integration/chat is included. Development source
keeps local core replacements; candidate manifests remove them and update internal
requirements to the selected release version.

A source history rewritten relative to origin/main fails the fast-forward prerequisite.
Resolve that history separately before a production release; release never forces main.

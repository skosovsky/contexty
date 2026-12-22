# PostgreSQL

Следуй [корневым правилам](../../../AGENTS.md). Контракт ConversationStateStore описан в [checkpoint-store](../../../docs/checkpoint-store.md). Проверь store.go, classify.go и общие сценарии internal/storetest. Сохраняй атомарность проверки ревизии и записи. Проверяй конфликт и отмену отдельно.

Из корня запусти `make check`, затем `make test-integration`. Тесты создают временные экземпляры PostgreSQL через Docker с TLS и tmpfs. Не подключай рабочие БД.

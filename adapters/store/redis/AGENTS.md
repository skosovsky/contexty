# Redis

Следуй [корневым правилам](../../../AGENTS.md) и [контракту хранилища](../../../docs/checkpoint-store.md). Проверь store.go, classify.go, doc.go и internal/storetest. Redis 7+ нужен для проверки ACL. Не распространяй TTL данных на активный ключ ревизии. Учитывай размещение ключей в одном слоте кластера.

Из корня выполни `make check` и `make test-integration`. Проверь CAS, TTL, отказ ACL и кластер на тестовых контейнерах. Не используй рабочий Redis.

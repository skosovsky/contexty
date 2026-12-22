> Архив подготовки v0.14.0. Команды, пути и незакрытые пункты относятся к декабрю 2026 года. Для текущей работы см. [оглавление](../README.md).

# contexty · Покрытие исследований 18.12.2026

Пути к отчётам даны от ai-libs. В первых двух таблицах имена отчётов сокращены относительно `audit-2026-12-18/contexty/` или `audit-2026-12-18/`. Последний столбец задаёт проверку, которую предстоит выполнить.

## Инженерные свойства и пригодность

| Отчёт, пункт | Задача | Что проверить |
|---|---|---|
| `README.md`, `snapshot.txt`, `relevance-upstream.md` R02 | [01](../tasks/0004-toolchain.md), [03](../tasks/0006-chat-contract.md) | Различить `6359d20` и ZIP `d542e863`. Совпадение 369 Go-файлов не исключает подмен ядра. Сохранить локальные чужие пути, исходные данные получить отдельно |
| `engineering-design.md` G01–02, G08–09, G18 | 01, [05](../tasks/0008-second-turn.md) | Quickstart автономен, ядро на stdlib, `CompileSnapshot` без чтения, `Compile` со store, явная публикация. Сохранить уже завершённый переход на `WithBudgetPipeline` из `docs/migration.md` без возврата API v0.11 |
| `engineering-design.md` G03, G15, A04 | 05 | `TestSecondTurn` проверяет именно второй ход, выбор хранения и контроль исходника. Это риск настроек приложения |
| `engineering-design.md` G04–05, G07, G13–14, C04 | [04](../tasks/0007-estimator-ownership.md) | `TestRound`, пределы 9/10/11, число за пределом точности float64, полный раунд, внешняя причина и отсутствие алиасов |
| `engineering-design.md` G06, C01–03 | 05 | `TestBYOT` и `TestHooks`, собственные типы и ABAB без вызова третьего обработчика |
| `engineering-runtime.md` G11, A07 | 04 | `TestAuditBudgetCounterOwnership` меняет указатель после возврата. Повтор ограничен 5, отдельный тест для символьной оценки |
| `engineering-runtime.md` G11–12, C15 | 04 | `TestAuditRoundBoundary`, остаток 5, неприкосновенные ID и JSON, отказ без повторной суммаризации |
| `engineering-runtime.md` C05–06, C09, C11, A08 | 02, 04, [14](../tasks/0017-summary-cas.md) | Повторить контроль из `runtime-race.log`. Pending-хвост, идентичность сводки, атомарный пакет, ожидание блокировки, задержка другого диалога |
| `engineering-runtime.md` G16 | 04 | Сравнить `BenchmarkBudgetPipeline_Truncate` со стабильной версией на одном стенде. БД отдельно в 02, сохранение chat в 03 и 07 |
| `relevance-design.md` R01, R06, R04 | 04, [07](../tasks/0010-continuation.md), [10](../tasks/0013-reduction.md) | Сопоставить threshold и keep у Eino/LangChain с защищёнными раундами. Совпадение пары не разрешает менять связанный префикс. Оригинал у приложения |
| `relevance-design.md` R07–09, `trim_test.go.txt` | [06](../tasks/0009-manual-projection.md) | Два прежних успешных воспроизведения становятся отказами. Ручная проекция остаётся доступной, отказ от отдельного неизменяемого API подтверждается работающим контролем в Mapper |
| `relevance-design.md` R07–09, `relevance-upstream.md` R03 | [08](../tasks/0011-composite-result.md) | Стандартное ограничение `ToolPayload`, опыт с порядком вложенных частей, условие второго адаптера, без потери скана |
| `relevance-upstream.md` R03, R09, `continuation_bridge_test.go.txt` | 03, 07 | Два варианта подписи Gemini, независимая проверка позиции, ID и префикса. Vercel служит сравнением. Кодек хоста не подтверждает пригодность базового Mapper |
| `relevance-upstream.md` R03, GPT‑6.2 Responses | 07, [15](../tasks/0018-final-budget.md) | Developer первым, после смены пользователя/организации или изменения связанной истории нет переноса reasoning. Изоляция принадлежит хосту |
| `relevance-upstream.md`, бюджет и запись кеша Gemini 4 | 15 | Сравнить символьную оценку, wire bytes, countTokens/count_tokens и usage. Проверить применимость порога 12.01.2027, не выдавать диагностику за прибыль |
| `relevance-upstream.md` R04–05, ADK Go | 14 | Отвергнуть устаревшую сводку при изменении покрытия, сохранить конкурентный хвост |
| `relevance-upstream.md` R04–05, тесты драйверов и chat | [02](../tasks/0005-stores.md), 03 | Подтвердить результаты копий на целевом графе. Смена минимума Go в chat по зависимости. Для хранилищ отдельно проверить формат checkpoint, ClearState, TTL, ACL и потерянное подтверждение CAS |

## Приоритеты и соседние библиотеки

| Источник | Задача | Проверка и владелец |
|---|---|---|
| `VERSIONS.md`, `PATCHES.md`, `PRIORITIES.md`, `contexty/{vuln,go1.27.5}.log` | 01 | Скан трёх модулей 3 → 0 расширить на четвёртый и сборку приложения. x/net, compress, gRPC проверить отдельно. Статические уведомления других библиотек не приписывать contexty |
| `PRIORITIES.md`, драйверы, OTel и SDK | 01–03, 07 | Отдельные графы, совместимость БД, смена схемы и URL по проверке metry, ноль сетевых запросов в fixture Gemini. Метрики и адаптер провайдера остаются у владельцев |
| `compatibility/README.md`, `compatibility/consumer.md` | 03 | Отличать четыре внешние сборки по 12 сценариев от проверки исполнения contexty. В отчёте iiko выполнялись другие библиотеки. Отмена графа принадлежит flowy, исход модели prompty, проверка полей guardy |
| `compatibility/contracts.md`, `contracts/contexty-prompty-probe/compat_test.go` | 03, 06, 07 | Повторить часть матрицы из 44 проверок на опубликованной и целевой связке. Сохранить исправленное ожидание developer и неизвестной роли, тесты владения, отмены, stream finish, reasoning, host wire checkpoint и BYOT. Сверить с задачами prompty 02–03, 05–06 и 14. Отсечь преждевременный commit и перенос неполного ответа, сохранить порядок фаз и обязательные ID либо отказать |
| `PRIORITIES.md`, `compatibility/contracts/contexty-prompty-probe/signals_test.go` | 05 | Второй сериализованный запрос проверять после сохранения. Отличать диагностический PASS с маркером от приёмки пути с очисткой. Передача в Kosmify не установлена |
| `compatibility/contracts/memory-retrieval-probes/canonical_test.go` | [13](../tasks/0016-source-variants.md) | Проверка канонического текста после допуска. Контракты источников принадлежат ragy и memy. Перед сборкой после отзыва ноль проекций |
| `ecosystem/{README,landscape,products}.md`, Kosmify | 03, 05, 07, 11 | Сохранить существующий mapper. У приложения остаются согласие и идентичность операции. Повторное подтверждение после перезапуска не означает второй эффект. Выбор/остановка вызовов у prompty, область/исполнение у toolsy |
| Те же отчёты, финдир iiko, внешний разработчик | 03, 08, 13 | История только по необходимости, у хоста проверка права и ревизии отчёта, чисел и результата. Для разового разбора счёта достаточно prompty. Общий цикл двух приложений и agenty в contexty не вводить |

## Расширение

Исходники — `capability-expansion-2026-12-18/contexty/`. Приоритет `market.md` про экономию уступает воспроизводимому отказу из `adoption.md` по решению `README.md`. После диагностики идут измерения, затем явная политика дополнительной цели.

| Источник | Задача | Что считать результатом |
|---|---|---|
| `adoption.md` P1, `README.md` 1 | [09](../tasks/0012-budget-failure.md) | Классификатор 3/2, типизированная причина с единицей и известностью, без приватных полей в строке и новых вызовов |
| `market.md` 1, Eino, LangChain, Vercel, `README.md` 2 | 10 | Сравнить 12 раундов и защищённые последние два. При достаточных заменах ноль сводок, сохранены связи и ссылки |
| `market.md` 2, tRPC-Agent-Go | 10 | Вход суммаризатора с инструкциями, схемами и резервом. Невместимый раунд останавливает вызовы до модели |
| `adoption.md`, адаптивное сжатие | 10 | Действующий порог и мягкая цель, сравнение фактов и числа вызовов. Автоматические повторы не вводить |
| `adoption.md` P2, `README.md` 3 | [11](../tasks/0014-optional-target.md) | Изолированный пропуск с причиной, следующая цель выполняется. В записанном содержимом нет частичных результатов, запрет хранения общего содержимого сохраняется. Не перехватывать отмену, ошибки доступа и подписи. Сравнить отдельное окно 1500 рун |
| `adoption.md` P2, расхождение по чтению прежних записей | [12](../tasks/0015-record-migration.md) | Одноразовый перенос отдельных манифестов и сохранённых записей. Проверить статусы, PreviousRecord, EstimateFor, различие предложенной и принятой сводки, возврат на копии и отказ нового runtime от старого формата |
| `market.md` 3, `adoption.md`, blob | 13 | Индекс проверяемых частей, повторная авторизация, изменение ревизии, контрольный оригинал 2219 байт. Смещения требуют доказательства целостности |
| `market.md` 4, LlamaIndex | 13 | При лимитах 14/4/3 допущены полный документ, выдержка, ни один. Обязательный оригинал защищён |
| `market.md` 5, Mastra | 14 | Устаревание по CAS, отказ при подмене digest принятой сводки ссылкой на предложение, время и доля невостребованных сводок. Очередь остаётся вне ядра |
| `adoption.md`, кеширование, `README.md` | 15 | Пример семантического и байтового отпечатков, отдельный контроль usage. Общий кеш отложен до измерений |

## Версии по графам

В `audit-2026-12-18/contexty/updates.tsv` 100 пар «модуль, обновление» для 50 разных путей, включая локальные подмены. Ниже кандидаты из среза. `dependencies.md` разделяет прямые, косвенные и прочие транзитивные зависимости. Сверять со всеми строками `requires.tsv`, в том числе без кандидатов. В каждой строке 01 отвечает за фактический MVS, проверку минимального Go и сканирование, 02 за тесты хранилищ, 03 за chat. Я — ядро, P — PostgreSQL, R — Redis, C — chat. Для собственного ядра v0.13.4 означает опубликованный контроль. Поставляемые четыре модуля должны совпасть по целевой версии v0.14.0 без локальных подмен.

| Путь | Исходная → кандидат | Где | Задачи |
|---|---|---|---|
| `github.com/Azure/go-ansiterm` | v0.0.0-20260917205352-e937bb47801a → v0.0.0-20261013165250-51075c6ea6bc | P, R | 01, 02 |
| `github.com/containerd/typeurl/v2` | v2.2.0 → v2.3.0 | P, R | 01, 02 |
| `github.com/dlclark/regexp2` | v1.11.0 → v1.12.0 | C | 01, 03 |
| `github.com/docker/go-connections` | v0.8.1 → v0.8.2 | P, R | 01, 02 |
| `github.com/ebitengine/purego` | v0.11.1 → v0.11.3 | P, R | 01, 02 |
| `github.com/gabriel-vasile/mimetype` | v1.4.15 → v1.4.16 | C | 01, 03 |
| `github.com/go-playground/validator/v10` | v10.30.5 → v10.30.6 | C | 01, 03 |
| `github.com/jackc/pgx/v5` | v5.11.0 → v5.13.0 | P | 01, 02 |
| `github.com/jackc/puddle/v2` | v2.2.2 → v2.2.4 | P | 01, 02 |
| `github.com/klauspost/compress` | v1.20.1 → v1.21.0 | P, R | 01, 02 |
| `github.com/klauspost/cpuid/v2` | v2.4.0 → v2.4.2 | R | 01, 02 |
| `github.com/lufia/plan9stats` | v0.0.0-20260802145828-341c2f0c90b5 → v0.0.0-20261101121723-be84dd9509a0 | P, R | 01, 02 |
| `github.com/magiconair/properties` | v1.18.12 → v1.19.0 | P, R | 01, 02 |
| `github.com/Microsoft/go-winio` | v0.6.2 → v0.6.4 | P, R | 01, 02 |
| `github.com/moby/moby/api` | v1.56.1 → v1.57.1 | P, R | 01, 02 |
| `github.com/moby/moby/client` | v0.6.1 → v0.6.4 | P, R | 01, 02 |
| `github.com/moby/sys/mountinfo` | v0.7.2 → v0.8.0 | P, R | 01, 02 |
| `github.com/moby/sys/sequential` | v0.7.0 → v0.8.0 | P, R | 01, 02 |
| `github.com/moby/sys/user` | v0.4.1 → v0.5.1 | P, R | 01, 02 |
| `github.com/redis/go-redis/v9` | v9.22.0 → v9.24.1 | R | 01, 02 |
| `github.com/rogpeppe/go-internal` | v1.14.1 → v1.16.0 | P, R | 01, 02 |
| `github.com/shirou/gopsutil/v4` | v4.26.9 → v4.26.11 | P, R | 01, 02 |
| `github.com/skosovsky/contexty` | v0.0.0 → v0.13.4 | P, R | 01, 02 |
| `github.com/skosovsky/contexty` | v0.12.0 → v0.13.4 | C | 01, 03 |
| `github.com/skosovsky/prompty` | v0.15.0 → v0.17.3 | C | 01, 03 |
| `github.com/stretchr/objx` | v0.5.3 → v0.9.0 | Я, P, R | 01, 02 |
| `github.com/testcontainers/testcontainers-go` | v0.44.0 → v0.45.0 | P, R | 01, 02 |
| `github.com/testcontainers/testcontainers-go/modules/postgres` | v0.44.0 → v0.45.0 | P | 01, 02 |
| `github.com/testcontainers/testcontainers-go/modules/redis` | v0.44.0 → v0.45.0 | R | 01, 02 |
| `github.com/zeebo/xxh3` | v1.1.0 → v1.2.1 | R | 01, 02 |
| `go.opentelemetry.io/auto/sdk` | v1.2.1 → v1.2.2 | P, R | 01, 02 |
| `go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp` | v0.72.0 → v0.73.0 | P, R | 01, 02 |
| `go.opentelemetry.io/otel` | v1.47.0 → v1.48.0 | P, R | 01, 02 |
| `go.opentelemetry.io/otel/log` | v1.47.0 → v1.48.0 | P, R | 01, 02 |
| `go.opentelemetry.io/otel/metric` | v1.47.0 → v1.48.0 | P, R | 01, 02 |
| `go.opentelemetry.io/otel/sdk` | v1.47.0 → v1.48.0 | P, R | 01, 02 |
| `go.opentelemetry.io/otel/sdk/metric` | v1.47.0 → v1.48.0 | P, R | 01, 02 |
| `go.opentelemetry.io/otel/trace` | v1.47.0 → v1.48.0 | P, R | 01, 02 |
| `go.yaml.in/yaml/v3` | v3.0.5 → v3.0.6 | Я, P, R, C | 01, 02, 03 |
| `golang.org/x/crypto` | v0.57.0 → v0.62.0 | P, R, C | 01, 02, 03 |
| `golang.org/x/mod` | v0.12.0 → v0.44.0 | R | 01, 02 |
| `golang.org/x/mod` | v0.41.0 → v0.44.0 | P, C | 01, 02, 03 |
| `golang.org/x/net` | v0.58.0 → v0.65.0 | P, R, C | 01, 02, 03 |
| `golang.org/x/sync` | v0.23.0 → v0.25.0 | P, C | 01, 02, 03 |
| `golang.org/x/sys` | v0.48.0 → v0.51.0 | P, R, C | 01, 02, 03 |
| `golang.org/x/term` | v0.46.0 → v0.49.0 | P, R, C | 01, 02, 03 |
| `golang.org/x/text` | v0.42.0 → v0.45.0 | P, R, C | 01, 02, 03 |
| `golang.org/x/time` | v0.11.0 → v0.16.0 | P, R | 01, 02 |
| `golang.org/x/tools` | v0.11.0 → v0.54.0 | R | 01, 02 |
| `golang.org/x/tools` | v0.49.0 → v0.54.0 | P, C | 01, 02, 03 |
| `google.golang.org/genproto/googleapis/rpc` | v0.0.0-20240903143218-8af14fe29dc1 → v0.0.0-20261214173527-5f09e1c32006 | P, R | 01, 02 |
| `google.golang.org/grpc` | v1.67.0 → v1.86.0 | P, R | 01, 02 |
| `google.golang.org/protobuf` | v1.34.2 → v1.36.12 | P, R | 01, 02 |

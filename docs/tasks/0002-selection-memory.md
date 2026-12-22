---
id: 0002
title: "Сократить копирование артефактов при выборе контекста"
status: done
priority: medium
created: 2026-10-12
---

## Зачем

Подготовка N кандидатов и A artifacts не должна N раз клонировать и сортировать весь набор artifacts. Убрать произведение N×A в объёме копируемого payload и поиске соответствующего artifact, сохранив существующие публичные API, ownership и результаты компиляции.

## Подтверждённая причина

`selection.go:98–123`, особенно вызов `snap.Artifacts()` внутри цикла кандидатов на строке 118. `conversation.go:121` вызывает `artifactMapValues` (`conversation_delta.go:322`): полный clone каждого artifact и сортировка. `attachCandidateArtifact` (`selection.go:214`) затем линейно ищет artifact по message ID и отдельно клонирует найденный.

Диагностический AAA-тест `TestAuditSelectionArtifactCloneMultiplicity` при N=A=10/100 показывает ровно 100/10000 вызовов `CloneExtension`, даже если ни один history message не связан с artifact. Это transient allocation churn, не доказательство утечки или удержания heap после GC.

На Apple M1 Max, darwin/arm64, artifact содержит JSON со строкой 1024 байта: при N=A=300 базовая подготовка расходует около 132 MB/op; с N=300 и A=0 — около 1.5 MB/op. Числа — диагностическая внутренняя стадия, не latency полного compile. Финальные raw logs и публичный compile benchmark приложены к audit evidence.

## Что сделать

Только contexty: `selectionCandidates`, привязка artifact, приватный индекс/материализация, необходимые тесты и документация. Проверить реальные вызовы из `selectOutput` и `CompileSnapshot`, в том числе несколько targets. Не изменять consumers, зависимости, протоколы persistence/replay, budget semantics, публичный тип snapshot. Не оптимизировать независимые горячие пути без отдельного подтверждения.

Сначала закрепить внутренний ownership/complexity контракт в документации и тестах; затем реализовать bounded lookup. Возможный дизайн: один приватный lookup по artifact ID или materialized message ID на подготовку и clone только на требуемой ownership boundary. Не отдавать host callback внутренний mutable payload. Не вводить глобальный cache.

## Обязательные инварианты

- `Artifacts()` продолжает отдавать детерминированно отсортированные owned copies.
- Изменения payload/Extensions/SourceRefs/Budget внутри callback, кандидата или результата не затрагивают snapshot и соседние результаты.
- Точное соответствие `artifact:` message ID, ContentRef/digest, selection priority, required refs, tool rounds, порядок/coverage/lineage остаются прежними.
- Materialization policy вызывается по прежнему контракту; typed media, invalid input, cancellation и ошибки сохраняются.
- BYOT Extensions сохраняют clone/codec семантику; число лишних внутренних clone-вызовов не закрепляется как публичный контракт.
- Ни один предыдущий snapshot не изменяется. Нет cache со временем жизни больше compile/request без отдельного контракта.

## Критерии готовности

1. Перенести приложенный fixture в AAA regression/benchmark. Тест, который сейчас утверждает N×A, является доказательством baseline; заменить его на linear upper bound при реализации. В изолированной стадии `selectionCandidates` число клонов artifact payload/extension для unmatched fixture должно быть не выше A. Для matched fixture отдельно отделить необходимые Message/Extension ownership clones от artifact lookup; число полных обходов/копирований набора artifacts не зависит от N. Для fixture без совпадений при N=A=100: <=100 вместо 10000; при 300: <=300 вместо 90000. Более строгий 0 допустим при безопасном внутреннем lookup.
2. Поиск привязки выполняется с одним индексом O(A+N), без полного линейного обхода A для каждого history candidate. Подтвердить review и scaling fixtures N/A независимо: A=0, A=10, A=100, A=300; N=10/100/300, matched и unmatched.
3. Не меньше трёх образцов benchmem baseline/candidate на одном toolchain/host, последовательно и без гонки с другими benchmark. Отдельно внутренняя стадия и `CompileSnapshot` с явной materialization policy, 0/1/4 targets. Fixture/setup до ResetTimer; per-call индексы, копии, validation внутри таймера.
4. На исходном fixture N=A=100/300 B/op и allocs/op должны уменьшиться относительно сохранённой базы; artifact lookup/copy component растёт линейно по A+N+M (M — совпавшие кандидаты), а не N×A. Не обещать линейность всего compile: digest/evidence/прочие стадии вне этой задачи. Timing регрессии разбирать отдельно, ns/op не считать переносимым CI-порогом.
5. AAA isolation/adversarial тесты: mutation в callback/выходе, большие JSON/binary payload, Extensions, одинаковые ID с новой revision, unmatched history, empty artifacts, invalid/canceled compile; сравнить output/ContentRefs до и после.
6. Пройти root contract/race suite и существующие selection/materialization/identity/budget/replay/checkpoint suites; affected integration modules — только если меняется их поведение. Сохранить точные команды, SHA и raw logs. Не подменять полноценную приёмку текущим ограниченным аудитом.

## Приёмка двумя независимыми субагентами

Оба проверяют один frozen candidate SHA/diff и одни итоговые логи.

- Reviewer A — полнота: таблица всех требований выше, выполнено/не выполнено, ссылки на доказательства, процент; цель 100%. Не измерять полноту количеством изменённых файлов.
- Reviewer B — корректность: независимо искать ошибки ownership, stale refs, изменения порядка, BYOT, cancellation, budgets и benchmark methodology. Цель: нет найденных неисправленных correctness bugs; отсутствие найденных ошибок не означает математического доказательства.
- После правок повторная проверка затронутых требований обоими; до этого задача не закрыта. Аудит постановки не равен приёмке реализации.

## Заметки

[Реализация 1a8012f](https://github.com/skosovsky/contexty/commit/1a8012fb8df83c3d6486837e19f44b65db0b50d9). Исходные ссылки относятся к состоянию до удаления архива.

# contexty: устранить повторное копирование всех artifacts при подготовке selection candidates

Статус: выполнено и принято 2026-10-12. Reviewer A — APPROVE, 22/22 PASS (100%); Reviewer B — APPROVE, найденных неисправленных ошибок 0. Итоговая приёмка: [acceptance.md](https://github.com/skosovsky/contexty/blob/1a8012f/docs/performance-memory-2026-10-12/acceptance.md), реализация и raw evidence: [README.md](https://github.com/skosovsky/contexty/blob/1a8012f/docs/performance-memory-2026-10-12/README.md).
База исследования: `08b2101e8c05a99f1cf05b2979fdb778b25eed46`.



### Evidence / воспроизведение


Артефакты аудита: `ai-libs/reviews/library-performance-2026-10-12/contexty/`: `audit_perf_test.go`, `bench-final.log`, `race.log`, `report.md`. Сохранить рядом с задачей или обеспечить относительную ссылку на полный evidence bundle. Создать изолированный checkout через `git archive` указанного SHA, скопировать `audit_perf_test.go` в корень; команды приведены в report.md. Первый `bench.log` содержит ошибку диагностического public fixture без materializer; это не library bug и не успешная проверка. Использовать исправленный `bench-final.log`.


## Локальный пакет доказательств и правила завершения

Самодостаточный пакет исходного аудита расположен рядом с задачей: `архив-задач/evidence/performance-memory-2026-10-12/` от корня этой библиотеки. Он содержит probes, raw logs и описание исследования; упоминания `ai-libs` и `/tmp` выше обозначают исходное место аудита, а не обязательные зависимости будущих проверок. Репозиторий библиотеки является единственным scope реализации.

Для воспроизведения создать изолированный checkout указанного baseline SHA, перенести probe-файлы в пакеты, указанные в report/README, и выполнить сохранённые команды с `GOWORK=off` и writable `GOCACHE`. Сохранённый `audit-run.py` сериализует Go-процессы, если воспроизводятся несколько аудитов: вызвать `python3 <путь-к-evidence>/audit-run.py go test ...` из нужного пакета/модуля. Установки cache/lock сами по себе не влияют на контракты библиотеки. Benchmark запускать отдельно от компиляции/race/другой тяжёлой нагрузки. Если baseline требует свою Go toolchain, сохранить её для candidate comparison.

Исходные characterization tests намеренно фиксируют старую неэффективность/retention. Их PASS подтверждает finding, а не завершение задачи; после исправления создать regression assertions на целевой контракт, не сохранять ожидание старого дефекта. Перенести постоянные regression tests/benchmarks в обычные test packages библиотеки. Не переносить затраты measured invocation в fixture setup ради gate.

Для окончательной приёмки заранее зафиксировать атомарный список обязательных требований. Reviewer A считает `100 × PASS / total`; FAIL, NOT RUN и частичные результаты не засчитываются. Reviewer B независимо ищет correctness/concurrency/compatibility ошибки и контрпримеры. DONE требует 100%/APPROVE A, APPROVE B без найденных неисправленных ошибок, все обязательные gates/checks PASS на одном final commit/tree. Новые изменения после verdict требуют повторной проверки затронутых требований обоими. Не менять знаменатель/пороги задним числом ради приёмки. Указать ограничения проверки: отсутствие найденных ошибок не является абсолютной гарантией.

Эта постановка не разрешает публикацию релиза, обновление consumer pins, изменения соседних библиотек или ослабление защит ради производительности. Текущий результат — исследование и задача; production-исправление ещё не выполнено.

## Goal

```text
Выполни архив-задач/performance-memory-2026-10-12.md. Доведи до приёмки двумя независимыми субагентами: полнота 100%, отсутствие найденных неисправленных ошибок.
```

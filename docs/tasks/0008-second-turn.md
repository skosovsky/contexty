---
id: 0008
title: "Сделать сохранение очищенной истории явным в quickstart"
status: done
priority: medium
created: 2026-12-18
---

## Зачем

`WithPromptSafe` подменяет текущий вход модели. `NewCurrentTurn` сохраняет исходник по умолчанию, следующий `Compile` с nil History загружает его. В синтетическом тесте маркер оказался даже в сериализованном запросе prompty. Данных о передаче в реальный сервис нет.

## Что сделать

1. В `docs/output-policy.md` до кода задать матрицу `CurrentTurnPersistRaw`, `CurrentTurnPersistPromptSafe`, `CurrentTurnPersistNone` и отсутствующей безопасной версии. В последнем случае `promptMessage` может вернуть исходник. Для обязательной очистки хост обязан проверить наличие и валидность очищенного сообщения до компиляции. Сохранить контракт `current_turn.go` без смены значения по умолчанию.
2. В `examples/quickstart/main.go` заменить показ одного хода с печатью исходника на два хода с `WithPersistence(CurrentTurnPersistPromptSafe)`, стабильными ID и явным CAS. Отдельно показать приложению с требованиями архива хранение оригинала вне истории модели либо проверку всех каналов через `OutputPolicy` при каждом чтении, включая дополнительные цели. Старые записи не очищаются автоматически. Не выводить необработанную историю в диагностику.
3. Синхронизировать README, `docs/api-guide.md`, `docs/migration.md` и проверки документации. Различить `Compile` со store, автономный `CompileSnapshot` и `Mapper.CommitTerminal`, которому сам хост передаёт допустимый для записи ход. Не объединять две схемы публикации одного хода.

## Критерии готовности

- [ ] `TestSecondTurn` из `audit-2026-12-18/contexty/engineering-design_test.go.txt` и `TestSecondTurnExecutionPersistence` из `audit-2026-12-18/compatibility/contracts/contexty-prompty-probe/signals_test.go` используют RAW-MARKER → clean, `DerivePersistenceState`, `CommitState` с исходной версией, перезапуск и новый ход next. Сравнить историю и JSON `MarshalExecution` после Mapper. В безопасном режиме присутствуют clean и next, маркер отсутствует на обоих ходах. В контрольном режиме с одним `WithPromptSafe` маркер воспроизводится на втором.
- [ ] При хранении оригинала он доступен только в разрешённом хранилище, проверка проекции убирает его для всех адресатов. Отказ проверки или отсутствие обязательной безопасной версии останавливает отправку. При `CurrentTurnPersistNone` первого хода в сохранённой истории нет. Ошибка CAS не публикует устаревший результат.
- [ ] `TestBYOT` сохраняет собственные userID и source без ручного JSON. `TestHooks` на `Compile` и `CompileSnapshot` даёт ABAB при сбое второго обработчика, третий не вызван, причина сохранена. Запуск примера не требует БД или сети, в stdout нет исходника.

## Заметки

[Реализация 41c8fb1](https://github.com/skosovsky/contexty/commit/41c8fb16900a2be0e9c08d5d74cc46c35ca6c838). Исходный номер 05. Исторические требования к v0.14.0 и исходные отметки сохранены. См. [карту работ](../history/README.md).

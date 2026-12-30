# Подключение агентов на рабочем месте

Для Codex откройте корень проекта. Там уже есть `AGENTS.md`, `.agents/skills/` и `.codex/`. Для запуска приложения и развёртывания на сервере адаптеры не нужны.

## Первый запуск другого клиента

Проверьте настройки и разрешения выбранного клиента. Скопируйте **содержимое одной папки** в корень своей рабочей копии, включая скрытые файлы. Не перемещайте сами шаблоны. Если у вас уже есть настройки с такими именами, сравните их вручную и сохраните личные изменения.

| Клиент | Папка шаблона | Что появится в корне | Что проверить после перезапуска |
|---|---|---|---|
| Claude Code | [claude](claude/) | `.claude/` и `CLAUDE.md` | Обёртки навыков и роли |
| Kimi Code CLI | [kimi](kimi/) | `.kimi-code/` | Роли и команды запуска |
| OpenCode | [opencode](opencode/) | `.opencode/` | Агенты и команды проекта |
| Antigravity | [antigravity](antigravity/) | `.agent/` | Правила и сценарии проекта |

В PowerShell из корня проекта выберите одно значение `claude`, `kimi`, `opencode` или `antigravity` для переменной `$client`. Пример остановится до копирования, если хотя бы один целевой путь занят.

```powershell
$client = 'claude'
if ($client -notin 'claude','kimi','opencode','antigravity') { throw 'Unknown client' }
if (!(Test-Path -LiteralPath './AGENTS.md')) { throw 'Open the repository root' }
$source = Get-ChildItem -LiteralPath "./docs/agents/adapters/$client" -Force -ErrorAction Stop
foreach ($item in $source) {
    if (Test-Path -LiteralPath (Join-Path '.' $item.Name)) { throw "Already exists: $($item.Name)" }
}
foreach ($item in $source) {
    Copy-Item -LiteralPath $item.FullName -Destination '.' -Recurse -ErrorAction Stop
}
```

Откройте новую сессию из корня. Попросите клиента перечислить доступные правила и разобрать одну задачу без изменения файлов. Сверьте результат с [руководством по запуску](../../agents-guide.md#4-совместимость-и-запуск). Если обязательный навык недоступен, проверьте пути и доверие к проекту.

Локальные копии игнорируются Git. После обновления ветки сравните их с шаблонами и перенесите нужные изменения вручную. Для отключения закройте клиент и перенесите только локальные копии из таблицы за пределы репозитория. Сохраните личные настройки. Общие навыки и файлы Codex оставьте на месте.

# Документация TeleCorp Analytics

## С чего начать

| Задача | Материалы |
|---|---|
| Запустить проект | [README](../README.md#как-запустить) · [Настройки](../.env.example) · [Установка](../DEPLOY.md) |
| Обновить стенд | [Релиз, резервная копия и откат](wave3-release.md) · [Ручная приёмка](wave3-manual-test.md) |
| Изменить приложение | [Правила](../AGENTS.md) · [Руководство разработчика](../CONTRIBUTING.md) · [Контракт API](../api/openapi.yaml) |
| Настроить AI-клиент для разработки | [Руководство](agents-guide.md) · [Необязательные адаптеры](agents/adapters/README.md) |
| Подключить ассистента к TeleCorp | [Навык MCP](skills/telecorp-mcp/SKILL.md) · [Права и доступ](rfc/10-ai-assistant-and-mcp.md) |
| Обсудить продукт | [Контекст команды](context/project.md) · [Функции](context/features.md) · [Идеи](context/ideas.md) · [Дизайн](design/README.md) |

## Требования и решения

RFC описывают договорённости на момент разработки. Текущее поведение проверяйте по коду, тестам и OpenAPI. Для нового предложения используйте [шаблон RFC](rfc/TEMPLATE.md).

- **Telegram и чаты** · [Синхронизация](rfc/01-telegram-sync.md) · [Фильтры](rfc/03-chat-search-filters.md) · [Подключение из UI](rfc/05-tg-connect-and-frontend-api.md) · [Теги](rfc/07-chat-tags.md)
- **AI и поиск** · [Саммари](rfc/02-ai-summary-and-search.md) · [Актуальность](rfc/08-ai-summary-recency.md) · [OpenSearch и векторы](rfc/09-vector-and-elastic-search.md) · [Ассистент и MCP](rfc/10-ai-assistant-and-mcp.md) · [Псевдонимизация](rfc/13-ai-summary-pseudonymisation.md) · [Очередь](rfc/14-durable-summary-queue.md)
- **Аналитика** · [Расчёт показателей чата](chat-analytics.md) · [Правила алертов](rfc/11-custom-ai-alerts.md) · [Конструктор метрик](rfc/12-custom-metrics-builder.md)
- **Инфраструктура** · [Авторизация и роли](rfc/04-auth-rbac.md) · [Наблюдаемость, CI и запуск](rfc/06-observability-ci-deploy.md)

## Исходные материалы

[Техническое задание](telecorp-spec.docx) · [PDF проекта](TeleCorp_Analytics.pdf) · [Схема архитектуры](architecture.png) · [Связи объектов](objects_and_relations.png) · [Требования и идеи Wave 3](wave3_backlog.md)

[Архив планов и аудитов](archive/README.md) хранит предыдущие срезы. Для нового прогона используйте текущий [чек-лист](wave3-manual-test.md).

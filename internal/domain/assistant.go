package domain

import (
	"context"
	"encoding/json"
)

// AssistantRole — роль автора сообщения в диалоге с LLM.
type AssistantRole string

const (
	AssistantRoleSystem    AssistantRole = "system"
	AssistantRoleUser      AssistantRole = "user"
	AssistantRoleAssistant AssistantRole = "assistant"
	AssistantRoleTool      AssistantRole = "tool"
)

// AssistantTurn — реплика истории, присланная клиентом. История недоверенная:
// допустимость роли проверяет usecase.
type AssistantTurn struct {
	Role    AssistantRole `json:"role"`
	Content string        `json:"content"`
}

// AssistantQuery — вопрос пользователя ассистенту.
type AssistantQuery struct {
	Question string          `json:"question"`
	History  []AssistantTurn `json:"history,omitempty"`
}

// AssistantChatCard — карточка чата в ответе ассистента.
type AssistantChatCard struct {
	ID          int64      `json:"id"`
	ContactName string     `json:"contact_name"`
	Status      ChatStatus `json:"status"`
	Reason      string     `json:"reason"`
	// URL — относительный путь к чату в веб-интерфейсе.
	URL string `json:"url"`
}

// AssistantAnswer — ответ ассистента. Chats и ToolsUsed никогда не nil:
// это обеспечивает usecase.
type AssistantAnswer struct {
	Answer    string              `json:"answer"`
	Chats     []AssistantChatCard `json:"chats"`
	ToolsUsed []string            `json:"tools_used"`
	// Degraded — поиск сообщений работал в резервном режиме.
	Degraded         bool `json:"degraded"`
	HistoryTruncated bool `json:"history_truncated"`
}

// ToolSpec — описание read-only инструмента для модели или MCP-клиента.
type ToolSpec struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	// InputSchema — JSON Schema аргументов.
	InputSchema json.RawMessage `json:"input_schema"`
}

// ToolChat — чат, найденный инструментом.
type ToolChat struct {
	ID          int64
	ContactName string
	Status      ChatStatus
	Reason      string
}

// ToolResult — результат вызова инструмента.
type ToolResult struct {
	// Content — JSON для модели.
	Content json.RawMessage
	Chats   []ToolChat
	// SensitiveValues — известные имена и username контактов из Content, которые
	// адаптер внешней LLM обязан псевдонимизировать.
	SensitiveValues []string
	Degraded        bool
}

// ToolCall — вызов инструмента, запрошенный моделью.
type ToolCall struct {
	ID   string
	Name string
	// Arguments — сырая JSON-строка от модели, может быть невалидной.
	Arguments string
}

// AssistantMessage — сообщение протокола LLM.
type AssistantMessage struct {
	Role    AssistantRole
	Content string
	// ToolCalls заполняется только для роли assistant.
	ToolCalls []ToolCall
	// ToolCallID связывает сообщение роли tool с вызовом инструмента.
	ToolCallID string
}

// AssistantReply — ответ LLM: текст и/или запрошенные вызовы инструментов.
type AssistantReply struct {
	Content   string
	ToolCalls []ToolCall
}

// AccessSource — канал, через который прочитаны данные, для журнала доступа.
type AccessSource string

const (
	AccessSourceAssistant AccessSource = "assistant"
	// AccessSourceMCP — внешний MCP-клиент, вошедший по API-токену.
	AccessSourceMCP AccessSource = "mcp"
)

type accessSourceKey struct{}

// WithAccessSource помечает контекст источником обращения к данным.
func WithAccessSource(ctx context.Context, source AccessSource) context.Context {
	return context.WithValue(ctx, accessSourceKey{}, source)
}

// AccessSourceFrom возвращает источник обращения; пустое значение считается
// отсутствующим.
func AccessSourceFrom(ctx context.Context) (AccessSource, bool) {
	source, ok := ctx.Value(accessSourceKey{}).(AccessSource)
	return source, ok && source != ""
}

type companyScopeKey struct{}

// WithCompanyScope задаёт компанию для вызовов без AuthClaims (dev-режим).
func WithCompanyScope(ctx context.Context, companyID int64) context.Context {
	return context.WithValue(ctx, companyScopeKey{}, companyID)
}

// CompanyScopeFrom возвращает компанию вызывающего. При наличии AuthClaims
// используется только их компания: явно заданная не подменяет её, даже если
// в claims компания некорректна. Неположительный ID считается отсутствующим.
func CompanyScopeFrom(ctx context.Context) (int64, bool) {
	companyID, _ := ctx.Value(companyScopeKey{}).(int64)
	if claims, ok := AuthClaimsFrom(ctx); ok {
		companyID = claims.CompanyID
	}
	if companyID <= 0 {
		return 0, false
	}
	return companyID, true
}

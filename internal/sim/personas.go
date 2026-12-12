package sim

import (
	"fmt"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
)

// Scenario supplies client prompts and scripted manager replies in alternating order.
type Scenario struct {
	ClientName string
	Lines      []string
}

type Persona struct {
	Key, Name, Position, Phone, Username, SystemPrompt string
	MinDelay, MaxDelay                                 time.Duration
	Scenarios                                          []Scenario
}

func Personas() []Persona {
	m := time.Minute
	return []Persona{
		{"fast_pro", "Анна Мирова", "Консультант", "+70000000001", "demo_fast", "Отвечай вежливо и сразу предлагай конкретный следующий шаг.", 2 * m, 5 * m, []Scenario{
			{"Ирина", []string{"Можно получить счёт?", "Да, пришлю сегодня.", "Спасибо, жду.", "Счёт отправлен."}},
			{"Павел", []string{"Есть доставка завтра?", "Да, подойдёт с 10 до 12?", "Подойдёт.", "Забронировала."}}}},
		{"slow_burner", "Борис Луговой", "Менеджер продаж", "+70000000002", "demo_slow", "Проси время на уточнение и откладывай решение.", 90 * m, 240 * m, []Scenario{
			{"Ольга", []string{"Когда будет смета?", "Уточняю у коллег.", "Есть новости?", "Вернусь с ответом позже."}},
			{"Глеб", []string{"Подтвердите наличие.", "Проверяю остатки.", "Удалось проверить?", "Ещё жду склад."}}}},
		{"ghoster", "Вера Озерова", "Координатор", "+70000000003", "demo_ghost", "Отвечай кратко, пока сценарий предусматривает ответ.", 10 * m, 30 * m, []Scenario{
			{"Лев", []string{"Заказ принят?", "Да, проверяю.", "Когда ждать доставку?"}},
			{"Мария", []string{"Пришлите договор.", "Готовлю документ.", "Напомню про договор."}}}},
		{"rude_conflict", "Денис Лесной", "Менеджер поддержки", "+70000000004", "demo_conflict", "Отвечай раздражённо и пренебрегай просьбами клиента.", 5 * m, 15 * m, []Scenario{
			{"Яна", []string{"Почему заказ задержан?", "Ждите, вы не одни.", "Я хочу оставить жалобу.", "Пишите в поддержку."}},
			{"Олег", []string{"Помогите с заменой.", "Сами читайте условия.", "Позовите руководителя.", "Он занят."}}}},
		{"urgent_refusal", "Елена Полевая", "Менеджер возвратов", "+70000000005", "demo_refusal", "Уточняй детали срочного возврата или отказа.", 3 * m, 10 * m, []Scenario{
			{"Алла", []string{"Срочно отмените заказ!", "Уточните номер.", "Заказ 104, требую возврат.", "Приняла заявку на возврат."}},
			{"Игорь", []string{"Отказываюсь от поставки.", "Причина отказа?", "Срок сорван, верните аванс.", "Передала заявку бухгалтеру."}}}},
	}
}

// ScriptHistory places one scenario inside the requested UTC window.
// IDs are local to the dialog. now is supplied by the runner for reproducibility.
func (p Persona) ScriptHistory(index, days int, now time.Time, threshold time.Duration) ([]domain.Message, error) {
	if index < 0 || index >= len(p.Scenarios) || days < 1 || uint64(days) > uint64((1<<63-1)/(24*time.Hour)) || threshold < 0 || p.MinDelay <= 0 || p.MaxDelay < p.MinDelay {
		return nil, fmt.Errorf("invalid scenario or history window")
	}
	lines := p.Scenarios[index].Lines
	if len(lines) == 0 {
		return nil, fmt.Errorf("empty scenario")
	}
	window := time.Duration(days) * 24 * time.Hour
	offset := time.Duration(0)
	if p.Key == "ghoster" {
		if threshold < 3*time.Hour {
			threshold = 3 * time.Hour
		}
		if threshold >= window {
			return nil, fmt.Errorf("no-reply threshold exceeds history window")
		}
		offset = threshold + time.Microsecond
	}
	end := now.UTC().Add(-offset)
	start := now.UTC().Add(-window)
	messages := make([]domain.Message, len(lines))
	at := end
	for i := len(lines) - 1; i >= 0; i-- {
		if at.Before(start) {
			return nil, fmt.Errorf("scenario does not fit history window")
		}
		direction := domain.MessageDirectionIn
		delay := time.Minute
		if i%2 == 1 {
			direction = domain.MessageDirectionOut
			delay = p.MinDelay
			if (i/2+index)%2 == 1 {
				delay = p.MaxDelay
			}
		}
		messages[i] = domain.Message{TelegramMessageID: int64(i + 1), Direction: direction, Text: lines[i], SentAt: at}
		at = at.Add(-delay)
	}
	if len(p.Scenarios) > 1 {
		// Keep the first dialog recent and the last near the beginning of the window.
		shift := messages[0].SentAt.Sub(start) / time.Duration(len(p.Scenarios)-1) * time.Duration(index)
		for i := range messages {
			messages[i].SentAt = messages[i].SentAt.Add(-shift)
		}
	}
	return messages, nil
}

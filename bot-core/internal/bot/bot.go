package bot

import (
	"Trainsales/internal/worker"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"
)

var mskZone = time.FixedZone("MSK", 3*60*60)

const pollErrorRetryDelay = 3 * time.Second

// Структуры для получения сообщений от Telegram
type Update struct {
	UpdateID int     `json:"update_id"`
	Message  Message `json:"message"`
}

type Message struct {
	Chat Chat   `json:"chat"`
	Text string `json:"text"`
}

type Chat struct {
	ID int64 `json:"id"`
}

type Bot struct {
	token         string
	client        *http.Client
	worker        *worker.Worker
	checkInterval time.Duration
	offset        int
	// Храним состояние диалога для каждого чата
	states  map[int64]*UserState
	stateMu sync.Mutex
}

type UserState struct {
	Step string // "await_from", "await_to", "await_date"
	From string
	To   string
}

func NewBot(token string, w *worker.Worker, checkInterval time.Duration) *Bot {
	if checkInterval <= 0 {
		checkInterval = 2 * time.Minute
	}
	return &Bot{
		token:         token,
		client:        &http.Client{Timeout: 60 * time.Second},
		worker:        w,
		checkInterval: checkInterval,
		states:        make(map[int64]*UserState),
	}
}

// Запуск прослушивания сообщений (Long Polling)
func (b *Bot) Start(ctx context.Context) {
	log.Println("[Telegram Bot] Запущен прием сообщений...")
	for {
		select {
		case <-ctx.Done():
			log.Println("[Telegram Bot] Прием сообщений остановлен.")
			return
		default:
			b.pollUpdates(ctx)
		}
	}
}

func (b *Bot) pollUpdates(ctx context.Context) {
	endpoint := fmt.Sprintf("https://api.telegram.org/bot%s/getUpdates?timeout=30&offset=%d", b.token, b.offset)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		log.Printf("[Telegram Bot] Ошибка создания запроса getUpdates: %v", err)
		sleepWithContext(ctx, pollErrorRetryDelay)
		return
	}

	resp, err := b.client.Do(req)
	if err != nil {
		if !errors.Is(err, context.Canceled) {
			log.Printf("[Telegram Bot] Ошибка getUpdates: %v", err)
			sleepWithContext(ctx, pollErrorRetryDelay)
		}
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		log.Printf("[Telegram Bot] getUpdates вернул статус %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
		sleepWithContext(ctx, pollErrorRetryDelay)
		return
	}

	var result struct {
		Ok          bool     `json:"ok"`
		Description string   `json:"description"`
		Result      []Update `json:"result"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		log.Printf("[Telegram Bot] Ошибка разбора ответа getUpdates: %v", err)
		sleepWithContext(ctx, pollErrorRetryDelay)
		return
	}

	if !result.Ok {
		log.Printf("[Telegram Bot] Telegram API вернул ok=false: %s", result.Description)
		sleepWithContext(ctx, pollErrorRetryDelay)
		return
	}

	for _, update := range result.Result {
		b.offset = update.UpdateID + 1
		if update.Message.Text != "" {
			b.handleMessage(update.Message.Chat.ID, update.Message.Text)
		}
	}
}

func (b *Bot) handleMessage(chatID int64, text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	lowerText := strings.ToLower(text)

	// Команда перезапуска
	if lowerText == "/start" || lowerText == "отмена" {
		b.stateMu.Lock()
		b.states[chatID] = &UserState{Step: "await_from"}
		b.stateMu.Unlock()
		b.sendMessage(chatID, "🚆 Привет! Я помогу найти билеты.\n\n<b>Откуда вы хотите поехать?</b> (напишите город)")
		return
	}

	b.stateMu.Lock()
	state, exists := b.states[chatID]
	if !exists {
		b.stateMu.Unlock()
		b.sendMessage(chatID, "Нажмите /start для начала поиска.")
		return
	}

	switch state.Step {
	case "await_from":
		state.From = text
		state.Step = "await_to"
		b.stateMu.Unlock()
		b.sendMessage(chatID, fmt.Sprintf("Отлично, откуда: <b>%s</b>.\n\n<b>Куда едем?</b>", html.EscapeString(text)))

	case "await_to":
		state.To = text
		state.Step = "await_date"
		b.stateMu.Unlock()
		b.sendMessage(chatID, "Принято.\n\n<b>Введите дату поездки в формате ГГГГ-ММ-ДД</b> (например, 2026-12-30):")

	case "await_date":
		from := state.From
		to := state.To
		b.stateMu.Unlock()

		if _, err := time.Parse("2006-01-02", text); err != nil {
			b.sendMessage(chatID, "❌ Неверный формат. Введите дату как <b>ГГГГ-ММ-ДД</b> (например, 2026-12-30):")
			return
		}

		todayMSK := time.Now().In(mskZone).Format("2006-01-02")
		if text < todayMSK {
			b.sendMessage(chatID, "❌ Нельзя отслеживать дату в прошлом. Введите сегодняшнюю или будущую дату в формате <b>ГГГГ-ММ-ДД</b>:")
			return
		}

		req := worker.Request{
			ChatID:         chatID,
			From:           from,
			To:             to,
			Date:           text,
			NumberOfPeople: 1, // По умолчанию 1 пассажир
		}

		id, err := b.worker.AddRequest(req)
		if err != nil {
			b.sendMessage(chatID, "❌ Ошибка базы данных. Попробуйте позже.")
			log.Printf("[Telegram Bot] Ошибка добавления заявки: %v", err)
			return
		}

		// Сбрасываем состояние
		b.stateMu.Lock()
		delete(b.states, chatID)
		b.stateMu.Unlock()

		msg := fmt.Sprintf(
			"✅ <b>Заявка #%d создана!</b>\nМаршрут: %s → %s\nДата: %s\n\nЯ проверю билеты в ближайшие %s и пришлю их вам, если они появятся в продаже.",
			id,
			html.EscapeString(req.From),
			html.EscapeString(req.To),
			html.EscapeString(req.Date),
			formatInterval(b.checkInterval),
		)
		b.sendMessage(chatID, msg)

	default:
		b.stateMu.Unlock()
	}
}

func (b *Bot) sendMessage(chatID int64, text string) {
	payload := map[string]any{
		"chat_id":    chatID,
		"text":       text,
		"parse_mode": "HTML",
	}

	body, err := json.Marshal(payload)
	if err != nil {
		log.Printf("[Telegram Bot] Ошибка сериализации сообщения для чата %d: %v", chatID, err)
		return
	}

	endpoint := fmt.Sprintf("https://api.telegram.org/bot%s/sendMessage", b.token)
	resp, err := b.client.Post(endpoint, "application/json", bytes.NewReader(body))
	if err != nil {
		log.Printf("[Telegram Bot] Ошибка отправки сообщения в чат %d: %v", chatID, err)
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		log.Printf("[Telegram Bot] sendMessage вернул статус %d для чата %d: %s",
			resp.StatusCode, chatID, strings.TrimSpace(string(respBody)))
	}
}

func sleepWithContext(ctx context.Context, d time.Duration) {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}

func formatInterval(d time.Duration) string {
	if d%time.Minute == 0 {
		return fmt.Sprintf("%d мин.", int(d.Minutes()))
	}
	if d%time.Second == 0 {
		return fmt.Sprintf("%d сек.", int(d.Seconds()))
	}
	return d.String()
}

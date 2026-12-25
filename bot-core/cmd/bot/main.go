package main

import (
	"Trainsales/internal/api"
	"Trainsales/internal/bot"
	"Trainsales/internal/config"
	"Trainsales/internal/notify"
	"Trainsales/internal/storage"
	"Trainsales/internal/worker"
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"
)

func main() {
	cfg := config.Load()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var onFound worker.OnFoundFunc
	if cfg.TelegramToken != "" {
		tg := notify.NewTelegram(cfg.TelegramToken)
		onFound = tg.Notify
		log.Println("Уведомления: Telegram Bot API")
	} else {
		log.Println("TELEGRAM_BOT_TOKEN не задан — уведомления будут выводиться только в консоль")
		onFound = func(req worker.Request, tickets []worker.FoundTicket) error {
			log.Printf("[Чат %d] Найдены билеты по заявке #%d:", req.ChatID, req.ID)
			for _, t := range tickets {
				log.Printf("  Поезд %s (%s -> %s), класс %s, мест: %d, цена: %.2f %s",
					t.TrainNumber, t.DepartureMsk, t.ArrivalMsk, t.Class, t.Seats, t.Price, t.Currency)
			}
			return nil
		}
	}

	store, err := storage.NewSQLite(cfg.DBPath)
	if err != nil {
		log.Fatalf("Не удалось открыть БД: %v", err)
	}
	defer store.Close()

	w := worker.NewWorker(cfg.CheckInterval, cfg.ParserURL, cfg.MaxConcurrency, store, onFound)

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		w.Run(ctx)
	}()

	if cfg.TelegramToken != "" {
		tgBot := bot.NewBot(cfg.TelegramToken, w, cfg.CheckInterval)

		wg.Add(1)
		go func() {
			defer wg.Done()
			tgBot.Start(ctx)
		}()
	}

	srv := api.NewServer(cfg.HTTPAddr, w)
	go func() {
		log.Printf("HTTP API запущен на %s (парсер: %s, потоков: %d)",
			cfg.HTTPAddr, cfg.ParserURL, cfg.MaxConcurrency)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("Ошибка HTTP-сервера: %v", err)
			stop()
		}
	}()

	<-ctx.Done()

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Printf("Ошибка остановки HTTP-сервера: %v", err)
	}

	wg.Wait()
	log.Println("Сервис полностью остановлен.")
}

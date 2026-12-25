package config

import (
	"log"
	"os"
	"strconv"
	"time"

	"github.com/joho/godotenv"
)

type Config struct {
	HTTPAddr       string
	ParserURL      string
	DBPath         string
	CheckInterval  time.Duration
	MaxConcurrency int
	TelegramToken  string
}

func Load() Config {
	_ = godotenv.Load()

	return Config{
		HTTPAddr:       getEnv("HTTP_ADDR", "127.0.0.1:8080"),
		ParserURL:      getEnv("PARSER_URL", "http://127.0.0.1:8000"),
		DBPath:         getEnv("DB_PATH", "tickets.db"),
		CheckInterval:  getDuration("CHECK_INTERVAL", 2*time.Minute),
		MaxConcurrency: getPositiveInt("MAX_CONCURRENCY", 1),
		TelegramToken:  os.Getenv("TELEGRAM_BOT_TOKEN"),
	}
}

func getEnv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func getDuration(key string, fallback time.Duration) time.Duration {
	v := os.Getenv(key)
	if v == "" {
		return fallback
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		log.Printf("[Config] Некорректный %s=%q, использую %v", key, v, fallback)
		return fallback
	}
	return d
}

func getPositiveInt(key string, fallback int) int {
	v := os.Getenv(key)
	if v == "" {
		return fallback
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		log.Printf("[Config] Некорректный %s=%q, использую %d", key, v, fallback)
		return fallback
	}
	return n
}

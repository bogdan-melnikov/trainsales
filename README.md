# Trainsales

An automated railway ticket availability monitor for Yandex Travel (`travel.yandex.ru`).  
Users submit trip tracking requests via a Telegram bot or REST API; a Go background worker periodically queries a Python Playwright-based scraper service and sends instant Telegram notifications with a direct booking link as soon as matching seats appear.

## Architecture

```mermaid
flowchart LR
    U["Telegram User"] <-->|"Long Polling / Bot API"| BOT["Go: internal/bot"]
    CLI["HTTP Client"] <-->|"REST API :8080"| API["Go: internal/api"]

    subgraph Go["bot-core (Go)"]
        BOT --> W["Worker (Ticker + Semaphore)"]
        API --> W
        W <--> DB[("SQLite (tickets.db)")]
        W --> N["Telegram Notifier"]
    end

    N -->|"Notification + Booking Link"| U
    W -->|"GET /tickets"| PYAPI["FastAPI (api.py :8000)"]

    subgraph Py["Parser Service (Python)"]
        PYAPI --> CACHE["In-Memory TTL Cache + Lock"]
        CACHE --> SCRAPER["Playwright Scraper (parser.py)"]
    end

    SCRAPER -->|"Headless Chrome"| YT["Yandex Travel API"]
```

### How It Works
1. A user creates a tracking request via the Telegram bot (`/start` wizard) or via `POST /tracks`.
2. Requests are persisted in a local SQLite database (`tickets.db`).
3. The Go background worker wakes up every `CHECK_INTERVAL`, cleans up past-date requests (MSK timezone), and queries the Python parser service with bounded concurrency (`MAX_CONCURRENCY`).
4. The Python FastAPI service checks its in-memory TTL cache (`CACHE_TTL_SECONDS`). On a cache miss, it launches headless Chrome via Playwright, intercepts Yandex Travel API search responses, and filters trains departing strictly on the requested date (MSK).
5. The Go worker filters available tickets by passenger count, optional carriage class, and optional max price.
6. When matching tickets are found, `bot-core` sends a formatted Telegram message with a direct Yandex Travel link and removes the fulfilled request from SQLite (if delivery fails, the request is kept for retry on the next cycle).

## Features
- **Telegram Bot Interface** — interactive step-by-step flow (`/start`, `отмена`) via Telegram Long Polling.
- **HTTP REST API** — healthcheck and CRUD endpoints for managing ticket tracking requests.
- **SQLite Persistence** — zero-CGO pure-Go SQLite storage (`modernc.org/sqlite`).
- **Smart Worker Loop** — configurable polling interval, concurrency semaphore, automatic cleanup of expired trip dates, and graceful shutdown on `SIGINT`/`SIGTERM`.
- **Parser Caching** — thread-safe in-memory TTL cache in FastAPI to avoid redundant browser runs.
- **Console Fallback** — runs without `TELEGRAM_BOT_TOKEN` (logs matched tickets to stdout for local testing).

## Tech Stack
- **Backend (`bot-core`)**: Go, `net/http`, `modernc.org/sqlite`, `github.com/joho/godotenv`, Telegram Bot API.
- **Parser Service**: Python 3.10+, FastAPI, Uvicorn, Playwright (Google Chrome).

## Project Structure

```text
.
├── api.py                        # FastAPI HTTP wrapper with TTL cache & lock
├── parser.py                     # Playwright scraper for Yandex Travel
├── requirements.txt              # Python dependencies
└── bot-core/
    ├── cmd/bot/main.go           # Application entrypoint & graceful shutdown
    ├── internal/
    │   ├── api/server.go         # REST API (/health, /tracks)
    │   ├── bot/bot.go            # Telegram Long Polling bot & dialog state
    │   ├── config/config.go      # Environment configuration loader
    │   ├── notify/telegram.go    # Telegram alert formatter & sender
    │   ├── storage/sqlite.go     # SQLite repository
    │   └── worker/worker.go      # Periodic checker & ticket filtering
    ├── .env.example              # Environment variables template
    ├── go.mod
    └── go.sum
```

## Environment Variables

### Go Service (`bot-core/.env`)

| Variable | Default | Description |
| :--- | :--- | :--- |
| `TELEGRAM_BOT_TOKEN` | *(empty)* | Telegram Bot API token from `@BotFather`. If empty, bot polling is disabled and alerts are logged to stdout. |
| `HTTP_ADDR` | `127.0.0.1:8080` | Address for the Go REST API. |
| `PARSER_URL` | `http://127.0.0.1:8000` | Base URL of the Python parser service. |
| `DB_PATH` | `tickets.db` | Path to the SQLite database file (relative to `bot-core/`). |
| `CHECK_INTERVAL` | `2m` | Polling interval (Go duration format, e.g. `30s`, `2m`, `5m`). |
| `MAX_CONCURRENCY` | `1` | Maximum concurrent parser requests from the worker. |

### Python Parser Service

| Variable | Default | Description |
| :--- | :--- | :--- |
| `CACHE_TTL_SECONDS` | `60` | Cache TTL in seconds for identical `(from_city, to_city, date)` queries. |

## Getting Started

### Prerequisites
- **Go** 1.22+ (check `bot-core/go.mod` for the toolchain version)
- **Python** 3.10+
- **Google Chrome** installed on the host machine (used by Playwright via `channel="chrome"`)

### 1. Run the Python Parser Service

```bash
python3 -m venv .venv
source .venv/bin/activate
pip install -r requirements.txt
playwright install chrome

CACHE_TTL_SECONDS=60 uvicorn api:app --host 127.0.0.1 --port 8000
```

Verify it is running:

```bash
curl http://127.0.0.1:8000/health
```

### 2. Configure and Run the Go Backend (`bot-core`)

Run from inside the `bot-core/` directory so `.env` and `tickets.db` resolve properly:

```bash
cd bot-core
cp .env.example .env
# Edit .env and set TELEGRAM_BOT_TOKEN (optional for local console mode)

go run ./cmd/bot
```

## REST API Reference

### Go Service (`bot-core`, default `127.0.0.1:8080`)

- `GET /health` — service health check.
- `POST /tracks` — create a new tracking request:
  ```bash
  curl -X POST http://127.0.0.1:8080/tracks \
    -H "Content-Type: application/json" \
    -d '{
      "chat_id": 123456789,
      "from": "Москва",
      "to": "Санкт-Петербург",
      "date": "2026-12-30",
      "number_of_people": 1,
      "class": "compartment",
      "max_price": 5000
    }'
  ```
  Supported `class` values (optional, empty = any): `platzkarte`, `compartment`, `sitting`, `lux`, `suite`.
- `GET /tracks?chat_id=123456789` — list active tracking requests for a chat.
- `DELETE /tracks/{id}` — delete a tracking request by ID.

### Python Parser (`api.py`, default `127.0.0.1:8000`)

- `GET /health` — parser health check and current cache TTL.
- `GET /tickets?from_city=Москва&to_city=Санкт-Петербург&date=2026-12-30` — fetch available trains for the given route and date.

## Disclaimer
This project interacts with the public web interface of Yandex Travel via browser automation and is intended for educational and personal use only.

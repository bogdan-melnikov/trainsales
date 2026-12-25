import json
import urllib.request
from datetime import datetime, timedelta, timezone
from playwright.sync_api import sync_playwright

CITIES = {
    "москва": "moscow",
    "moscow": "moscow",
    "санкт-петербург": "saint-petersburg",
    "спб": "saint-petersburg",
    "питер": "saint-petersburg",
    "saint petersburg": "saint-petersburg",
    "казань": "kazan",
    "kazan": "kazan",
    "нижний новгород": "nizhny-novgorod",
    "екатеринбург": "yekaterinburg",
    "сочи": "sochi",
    "адлер": "adler",
    "краснодар": "krasnodar",
    "ростов-на-дону": "rostov-on-don",
    "самара": "samara",
    "воронеж": "voronezh",
    "новосибирск": "novosibirsk",
    "ярославль": "yaroslavl",
    "вологда": "vologda",
    "мурманск": "murmansk",
    "петрозаводск": "petrozavodsk",
    "калининград": "kaliningrad",
    "минск": "minsk",
    "тула": "tula"
}


MSK_TZ = timezone(timedelta(hours=3))


def detect_current_city() -> str:
    """Определяет текущий город пользователя по IP-адресу."""
    try:
        with urllib.request.urlopen("http://ip-api.com/json/", timeout=5) as response:
            data = json.loads(response.read().decode("utf-8"))
            city = data.get("city")
            if city:
                return city
    except Exception:
        pass
    return "Москва"


def get_city_slug(city_name: str) -> str:
    """Превращает название города в код (slug) для ссылки Яндекса."""
    clean_name = city_name.strip().lower()
    return CITIES.get(clean_name, clean_name)


def format_msk_time(utc_string: str) -> str:
    """Переводит ISO-строку (например, '2026-12-30T21:01:00Z' или со смещением) в московское время '31.12.2026 00:01'."""
    if not utc_string:
        return ""
    normalized = utc_string[:-1] + "+00:00" if utc_string.endswith("Z") else utc_string
    dt = datetime.fromisoformat(normalized)
    if dt.tzinfo is None:
        dt = dt.replace(tzinfo=timezone.utc)
    dt_msk = dt.astimezone(MSK_TZ)
    return dt_msk.strftime("%d.%m.%Y %H:%M")


def get_yandex_tickets(from_city: str = "", to_city: str = "", date: str = "") -> list:
    """Принимает города и дату, возвращает поезда с билетами строго на выбранную дату по МСК."""
    if not from_city.strip():
        from_city = detect_current_city()

    from_slug = get_city_slug(from_city)

    if not to_city.strip():
        if from_slug == "moscow":
            to_city = "Санкт-Петербург"
        else:
            to_city = "Москва"

    to_slug = get_city_slug(to_city)

    if not date.strip():
        date = datetime.now().strftime("%Y-%m-%d")

    # Форматируем целевую дату в 'ДД.ММ.ГГГГ' для строгой фильтрации
    expected_date_str = datetime.strptime(date, "%Y-%m-%d").strftime("%d.%m.%Y")

    base = "https://travel.yandex.ru/trains/"
    target_url = base + from_slug + "--" + to_slug + "/?when=" + date

    available_trains = []
    search_finished = False

    with sync_playwright() as p:
        context = p.chromium.launch_persistent_context(
            user_data_dir="./chrome_profile",
            channel="chrome",
            headless=False,
            args=[
                "--headless=new",
                "--disable-blink-features=AutomationControlled",
                "--user-agent=Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
            ],
            viewport={"width": 1280, "height": 800}
        )

        page = next(iter(context.pages)) if context.pages else context.new_page()
        page.add_init_script("Object.defineProperty(navigator, 'webdriver', {get: () => undefined})")

        def handle_response(response):
            nonlocal search_finished
            if "api/" in response.url and response.status == 200:
                try:
                    data = response.json()
                    if isinstance(data, dict) and "variants" in data:
                        if data.get("status") == "DONE":
                            for variant in data["variants"]:
                                forward_list = variant.get("forward", [])
                                if not forward_list:
                                    continue

                                segment = next(iter(forward_list))
                                classes = segment.get("tariffs", {}).get("classes", {})

                                if classes:
                                    dep_msk = format_msk_time(segment.get("departure"))
                                    
                                    # Оставляем только поезда, отправляющиеся строго в выбранный день
                                    if dep_msk.startswith(expected_date_str):
                                        train_info = {
                                            "number": segment.get("train", {}).get("displayNumber"),
                                            "departure_msk": dep_msk,
                                            "arrival_msk": format_msk_time(segment.get("arrival")),
                                            "from_station": segment.get("stationFrom", {}).get("title"),
                                            "to_station": segment.get("stationTo", {}).get("title"),
                                            "tickets": classes
                                        }
                                        available_trains.append(train_info)

                            search_finished = True
                except Exception as e:
                    if "variants" in response.url:
                        print(f"Ошибка разбора JSON: {e}")

        page.on("response", handle_response)

        try:
            print(f"Ищу билеты: {from_city} — {to_city} на {date}...")
            page.goto(target_url, wait_until="domcontentloaded", timeout=30000)

            for _ in range(60):
                if search_finished:
                    page.wait_for_timeout(1500)
                    break
                page.wait_for_timeout(1000)

            if not search_finished:
                raise TimeoutError(
                    f"Превышено время ожидания ответа от Яндекс.Путешествий ({from_city} -> {to_city}, {date})"
                )
        finally:
            context.close()

    return available_trains


if __name__ == "__main__":
    from_input = input("Откуда едем (Enter — определить текущий город): ").strip()
    to_input = input("Куда едем (Enter — Москва или СПб): ").strip()
    date_input = input("Дата в формате ГГГГ-ММ-ДД (Enter — сегодня): ").strip()

    trains = get_yandex_tickets(from_input, to_input, date_input)

    print(f"Найдено поездов с билетами: {len(trains)}")
    print(json.dumps(trains, ensure_ascii=False, indent=2))

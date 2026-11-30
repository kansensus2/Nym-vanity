# Nym Vanity

**Генератор красивых адресов Nym (`n1…`) с ускорением на видеокарте** · *Vanity address generator for the Nym / Nyx chain with GPU acceleration*

> **Сообщество NYM** — неофициальная программа от сообщества NYM. Не связана с компанией Nym Technologies.
> *Unofficial NYM community tool. Not affiliated with Nym Technologies.*

![Nym Vanity на GTX 1080](docs/screenshots/main-gtx1080-ru.png)

| Поиск (English UI) | Оплата длинных шаблонов |
|---|---|
| ![search](docs/screenshots/search-en.png) | ![payment](docs/screenshots/payment-ru.png) |

---

## Возможности

- **Три режима:** мнемоника 24 слова / 12 слов (импортируется в Nym Wallet, Keplr, nym-cli) или «сырой» приватный ключ (в ~100 раз быстрее).
- **Шаблон:** начало (сразу после `n1`), окончание, «содержит в любом месте»; в CLI — регулярное выражение.
- **CPU, GPU или CPU + GPU.** OpenCL-ядро (проверено на NVIDIA; AMD и Intel с OpenCL-драйвером должны работать); несколько видеокарт одновременно.
  На GTX 1080: ~95 млн адресов/с в режиме ключа и ~50 тыс./с в режиме мнемоники (CPU i5-11400: ~3,3 млн и ~4,6 тыс./с).
- **Мониторинг:** загрузка, температура, мощность и вентилятор видеокарт (NVML), загрузка CPU; температура CPU — через MSI Afterburner или HWiNFO. Пауза GPU при перегреве.
- **Надёжность:** каждая видеокарта работает в отдельном процессе — сбой драйвера не роняет программу; автоматический «лёгкий» режим ядра для капризных драйверов.
- **9 языков интерфейса:** English, Русский, Українська, Español, Français, Deutsch, Português, 中文, العربية.
- **Окно в стиле сайта Nym** (локальный интерфейс в Edge `--app`), плюс консольная версия `nym-vanity-cli.exe`.
- Найденные адреса сохраняются в `nym_vanity_found.txt` рядом с программой, кнопка «Скопировать всё».

## Безопасность

- Ключи генерируются **только на вашем компьютере** и никуда не отправляются.
- Единственный сетевой запрос — чтение публичных данных блокчейна Nyx (`api.nymtech.net`) для проверки оплаты.
- Интерфейс доступен только с `127.0.0.1` по случайному порту и секретному токену.
- Каждый найденный адрес перепроверяется на CPU, перед стартом — самотест на известных векторах BIP39/BIP32.
- Файл `nym_vanity_found.txt` содержит приватные ключи: храните его в секрете и удалите после импорта в кошелёк.

## Цены

Шаблоны до **4 символов** в каждом поле — **бесплатно**. Дальше цена зависит от самого длинного поля:

| Символов | 5 | 6 | 7 | 8 | 9 | 10 | 12 | 15 | 20 |
|---|---|---|---|---|---|---|---|---|---|
| NYM за первый адрес | 50 | 83 | 139 | 231 | 384 | 639 | 1 769 | 8 155 | 104 141 |

Каждый следующий символ — примерно ×1,66, каждый следующий адрес удваивает сумму; сумма не превышает 1 млрд NYM (весь запас монет). Регулярное выражение (CLI) оценивается как 7 символов.
Оплата — переводом NYM на `n1w66ywc7t8meudzen6ynejhmd8cxcf8eqc6t4q2` с кодом заказа в memo; программа сама находит перевод в блокчейне и запускает поиск.

## Скачать

Готовые `nym-vanity.exe` (окно) и `nym-vanity-cli.exe` (консоль) для Windows 10/11 x64 — в разделе **Releases**.
Для режимов мнемоники нужен словарь BIP39 `english.txt` — программа скачает его сама при первом запуске.

## Сборка

Нужен Go 1.24+, без cgo и сторонних зависимостей.

```bash
./build.sh            # собирает nym-vanity.exe и nym-vanity-cli.exe в ./dist
go test ./...         # тесты (на Linux; GPU-ядро проверяется через gputest/harness.c и gcc)
```

`tools/pestack` увеличивает резерв стека главного потока в PE-заголовке до 32 МБ — компилятор OpenCL в драйвере NVIDIA переполняет стандартные 2 МБ.

## Как устроено

BIP39 → seed (PBKDF2-HMAC-SHA512) → BIP32 `m/44'/118'/0'/0/0` → secp256k1 → RIPEMD160(SHA256(pubkey)) → bech32 с префиксом `n`.
На GPU ключи перебираются «шагом» k, k+1, … с пакетным обращением (трюк Монтгомери); в режиме мнемоники весь путь (PBKDF2 2048 раундов, BIP32, хеши) считается в ядре.

| Файл | Что внутри |
|---|---|
| `secp256k1.go`, `hashes.go`, `bip.go` | криптография на CPU |
| `kernel.cl`, `consts.cl`, `gpu_*.go` | OpenCL-ядро и хост через `OpenCL.dll` |
| `gpuproc.go`, `gpuslots.go` | процессы-исполнители для каждой видеокарты |
| `engine.go`, `workers.go` | управление поиском |
| `gui.go`, `web/` | окно и переводы (`web/i18n.py` → `web/i18n.js`) |
| `sensors_*.go` | NVML, PDH, Afterburner/HWiNFO |
| `pay.go` | цены и проверка оплаты в блокчейне Nyx |

---

### English

Nym Vanity finds Nym addresses (`n1…`) with a chosen start, end or substring. It runs on CPU, one or more GPUs (OpenCL; tested on NVIDIA) or both, shows GPU temperature/power/fan, pauses on overheating and isolates each GPU in its own process so a driver crash never takes the app down. Modes: 24/12-word mnemonic (imports into Nym Wallet, Keplr, nym-cli) or raw private key (~100× faster). Keys never leave your computer; the only network call reads public Nyx chain data to verify payments. Patterns up to 4 characters per field are free; longer ones are paid in NYM (see the table above). Build with Go 1.24: `./build.sh`.

## License

[MIT](LICENSE)

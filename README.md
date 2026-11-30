# Nym Vanity

**Генератор красивых адресов Nym (`n1…`) с ускорением на видеокарте** · *Vanity address generator for the Nym / Nyx chain with GPU acceleration*

> **Сообщество NYM** — неофициальная программа от сообщества NYM. Не связана с компанией Nym Technologies.
> *Unofficial NYM community tool. Not affiliated with Nym Technologies.*

![Nym Vanity на GTX 1080](docs/screenshots/main-gtx1080-ru.png)

| Поиск (English UI) | Оплата длинных шаблонов |
|---|---|
| ![search](docs/screenshots/search-en.png) | ![payment](docs/screenshots/payment-ru.png) |

**Язык / Language:** [Русский](#русский) · [English](#english)

---

## Русский

### Возможности

- **Три режима:** мнемоника 24 слова / 12 слов (импортируется в Nym Wallet, Keplr, nym-cli) или «сырой» приватный ключ (в ~100 раз быстрее).
- **Шаблон:** начало (сразу после `n1`), окончание, «содержит в любом месте»; в CLI — регулярное выражение.
- **CPU, GPU или CPU + GPU.** OpenCL-ядро (проверено на NVIDIA; AMD и Intel с OpenCL-драйвером должны работать); несколько видеокарт одновременно.
  На GTX 1080: ~95 млн адресов/с в режиме ключа и ~50 тыс./с в режиме мнемоники (CPU i5-11400: ~3,3 млн и ~4,6 тыс./с).
- **Мониторинг:** загрузка, температура, мощность и вентилятор видеокарт (NVML), загрузка CPU; температура CPU — через MSI Afterburner или HWiNFO. Пауза GPU при перегреве.
- **Надёжность:** каждая видеокарта работает в отдельном процессе — сбой драйвера не роняет программу; автоматический «лёгкий» режим ядра для капризных драйверов.
- **9 языков интерфейса:** English, Русский, Українська, Español, Français, Deutsch, Português, 中文, العربية.
- **Окно в стиле сайта Nym** (локальный интерфейс в Edge `--app`), плюс консольная версия `nym-vanity-cli.exe`.
- Найденные адреса сохраняются в `nym_vanity_found.txt` рядом с программой, кнопка «Скопировать всё».

### Безопасность

- Ключи генерируются **только на вашем компьютере** и никуда не отправляются.
- Единственный сетевой запрос — чтение публичных данных блокчейна Nyx (`api.nymtech.net`) для проверки оплаты.
- Интерфейс доступен только с `127.0.0.1` по случайному порту и секретному токену.
- Каждый найденный адрес перепроверяется на CPU, перед стартом — самотест на известных векторах BIP39/BIP32.
- Файл `nym_vanity_found.txt` содержит приватные ключи: храните его в секрете и удалите после импорта в кошелёк.

### Цены

Шаблоны до **4 символов** в каждом поле — **бесплатно**. Дальше цена зависит от самого длинного поля:

| Символов | 5 | 6 | 7 | 8 | 9 | 10 | 12 | 15 | 20 |
|---|---|---|---|---|---|---|---|---|---|
| NYM за первый адрес | 50 | 83 | 139 | 231 | 384 | 639 | 1 769 | 8 155 | 104 141 |

Каждый следующий символ — примерно ×1,66, каждый следующий адрес удваивает сумму; сумма не превышает 1 млрд NYM (весь запас монет). Регулярное выражение (CLI) оценивается как 7 символов.
Оплата — переводом NYM на `n1w66ywc7t8meudzen6ynejhmd8cxcf8eqc6t4q2` с кодом заказа в memo; программа сама находит перевод в блокчейне и запускает поиск.

### Скачать

Windows 10/11 x64:

- [`nym-vanity.exe`](nym-vanity.exe) — программа с окном
- [`nym-vanity-cli.exe`](nym-vanity-cli.exe) — консольная версия

Установка не нужна: скачайте и запустите. Для режимов мнемоники нужен словарь BIP39 `english.txt` — программа скачает его сама при первом запуске.
Windows SmartScreen может предупредить о неизвестном издателе: «Подробнее» → «Выполнить в любом случае».

---

## English

### Features

- **Three modes:** 24-word / 12-word mnemonic (imports into Nym Wallet, Keplr, nym-cli) or raw private key (~100× faster).
- **Pattern:** start (right after `n1`), end, "contains anywhere"; regular expressions in the console version.
- **CPU, GPU or CPU + GPU.** OpenCL kernel (tested on NVIDIA; AMD and Intel with an OpenCL driver should work); several GPUs at once.
  On a GTX 1080: ~95 million addresses/s in key mode and ~50 thousand/s in mnemonic mode (i5-11400 CPU: ~3.3 million and ~4.6 thousand/s).
- **Monitoring:** GPU load, temperature, power and fan (NVML), CPU load; CPU temperature via MSI Afterburner or HWiNFO. GPU pauses when overheating.
- **Reliability:** each GPU runs in its own process, so a driver crash never takes the app down; automatic "lite" kernel mode for picky drivers.
- **9 UI languages:** English, Русский, Українська, Español, Français, Deutsch, Português, 中文, العربية.
- **Window in Nym website style**, plus the console version `nym-vanity-cli.exe`.
- Found addresses are saved to `nym_vanity_found.txt` next to the program; one-click "Copy all".

### Security

- Keys are generated **only on your computer** and are never sent anywhere.
- The only network request reads public Nyx chain data (`api.nymtech.net`) to verify payments.
- The UI is served only on `127.0.0.1`, on a random port with a secret token.
- Every found address is re-checked on the CPU; a self-test against known BIP39/BIP32 vectors runs before each start.
- `nym_vanity_found.txt` contains private keys: keep it secret and delete it after importing into your wallet.

### Pricing

Patterns up to **4 characters** in each field are **free**. Beyond that the price depends on the longest field:

| Characters | 5 | 6 | 7 | 8 | 9 | 10 | 12 | 15 | 20 |
|---|---|---|---|---|---|---|---|---|---|
| NYM for the first address | 50 | 83 | 139 | 231 | 384 | 639 | 1,769 | 8,155 | 104,141 |

Each extra character costs about ×1.66, each extra address doubles the total; the total never exceeds 1 billion NYM (the entire supply). A regular expression (console) is priced as 7 characters.
Payment: send NYM to `n1w66ywc7t8meudzen6ynejhmd8cxcf8eqc6t4q2` with the order code in the memo; the program finds the transfer on chain and starts the search automatically.

### Download

Windows 10/11 x64:

- [`nym-vanity.exe`](nym-vanity.exe) — windowed app
- [`nym-vanity-cli.exe`](nym-vanity-cli.exe) — console version

No installation needed: download and run. Mnemonic modes need the BIP39 wordlist `english.txt`; the program downloads it on first launch.
Windows SmartScreen may warn about an unknown publisher: "More info" → "Run anyway".

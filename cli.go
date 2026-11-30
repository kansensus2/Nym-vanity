package main

// Консольный режим (nym-vanity-cli.exe): интерактивное меню или параметры командной строки.

import (
	"bufio"
	"flag"
	"fmt"
	"math"
	"os"
	"os/signal"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"time"
)

var cliLang = "ru"

var cliText = map[string][2]string{
	"title":     {"Nym Vanity %s — генератор красивых адресов Nym (n1...)", "Nym Vanity %s — vanity address generator for Nym (n1...)"},
	"prep":      {"Подготовка таблиц secp256k1... ", "Preparing secp256k1 tables... "},
	"prepok":    {"готово, самопроверка пройдена.", "done, self-test passed."},
	"selffail":  {"самопроверка не пройдена", "self-test failed"},
	"mode":      {"Выберите режим:", "Choose mode:"},
	"mode1":     {"  1 — мнемоника 24 слова (для Nym Wallet, Keplr)   [по умолчанию]", "  1 — 24-word mnemonic (Nym Wallet, Keplr)   [default]"},
	"mode2":     {"  2 — мнемоника 12 слов", "  2 — 12-word mnemonic"},
	"mode3":     {"  3 — только приватный ключ: в сотни раз быстрее, но НЕ импортируется в Nym Wallet", "  3 — private key only: hundreds of times faster, but NOT importable into Nym Wallet"},
	"mode3b":    {"      (подходит для Keplr «Import private key» и nyxd)", "      (works with Keplr \"Import private key\" and nyxd)"},
	"modeq":     {"Режим [1]: ", "Mode [1]: "},
	"looks":     {"Адрес выглядит так: n1xxxxxxxx...xxxxxx. Допустимые символы:", "Address looks like n1xxxxxxxx...xxxxxx. Allowed characters:"},
	"looks2":    {"(нет букв b, i, o и цифры 1). Оставьте поле пустым, чтобы пропустить.", "(no b, i, o or digit 1). Leave a field empty to skip it."},
	"qprefix":   {"Начало адреса после n1: ", "Start after n1:  "},
	"qsuffix":   {"Окончание адреса:      ", "End of address:  "},
	"qcontains": {"Содержит в любом месте: ", "Contains anywhere: "},
	"needone":   {"  ! Нужно заполнить хотя бы одно поле.", "  ! Fill in at least one field."},
	"qcount":    {"Сколько адресов найти [1]: ", "How many addresses [1]: "},
	"gpuwait":   {"Подготовка видеокарты (при первом запуске — до минуты)...", "Preparing GPU (up to a minute on first run)..."},
	"gpuwait2":  {"  ...ещё готовится: %s", "  ...still preparing: %s"},
	"devq":      {"Чем считать?  1 — только CPU   2 — только видеокарта   3 — CPU + видеокарта  [3]: ", "Compute on?  1 — CPU only   2 — GPU only   3 — CPU + GPU  [3]: "},
	"payhdr":    {"Платный поиск: самая длинная строка — %d симв., первый адрес — %s NYM, каждый следующий удваивает сумму (не больше 1 млрд NYM).", "Paid search: longest field is %d chars, first address costs %s NYM, each further address doubles the total (capped at 1 billion NYM)."},
	"payinst":   {"Отправьте %s NYM (например, из Nym Wallet → Send):\n  Адрес:  %s\n  Сумма:  %s NYM\n  Memo:   %s   <- ОБЯЗАТЕЛЬНО, без него оплата не найдётся", "Send %s NYM (e.g. Nym Wallet → Send):\n  Address: %s\n  Amount:  %s NYM\n  Memo:    %s   <- REQUIRED, the payment can't be found without it"},
	"paywait":   {"Жду перевод, проверяю блокчейн каждые 15 с (Ctrl+C — выйти, заказ сохранится)...", "Waiting for the transfer, checking the chain every 15 s (Ctrl+C to quit, the order is kept)..."},
	"payok":     {"Оплата получена (tx %s). Запускаю поиск.", "Payment received (tx %s). Starting the search."},
	"payerr":    {"  проверка: %v", "  check: %v"},
	"community": {"Сообщество NYM — неофициальная программа от сообщества NYM. Не связана с компанией Nym Technologies.", "NYM Community — unofficial tool by the NYM community. Not affiliated with Nym Technologies."},
	"crash":     {"Непредвиденная ошибка: %v\nПодробности в журнале: %s", "Unexpected error: %v\nDetails in the log: %s"},
	"logat":     {"Журнал: %s", "Log: %s"},
	"gpuno":     {"Видеокарта недоступна: %s", "GPU unavailable: %s"},
	"running":   {"Режим: %s | CPU-потоков: %d | GPU: %s", "Mode: %s | CPU threads: %d | GPU: %s"},
	"mmn":       {"мнемоника %d слов", "%d-word mnemonic"},
	"mkey":      {"приватный ключ", "private key"},
	"off":       {"выкл", "off"},
	"diff":      {"Сложность: ~%s попыток на один адрес", "Difficulty: ~%s attempts per address"},
	"ctrlc":     {"Остановить: Ctrl+C", "Stop: Ctrl+C"},
	"status":    {"Проверено: %s | %s адр/с", "Checked: %s | %s addr/s"},
	"eta":       {" | 50%% шанс через ~%s", " | 50%% chance in ~%s"},
	"foundn":    {"  НАЙДЕН #%d:  %s", "  FOUND #%d:  %s"},
	"mn":        {"  Мнемоника:  %s", "  Mnemonic:  %s"},
	"pk":        {"  Приватный ключ (hex):  %s", "  Private key (hex):  %s"},
	"stopped":   {"Остановлено.", "Stopped."},
	"saved":     {"Сохранено в %s\nХраните файл в секрете и удалите его после импорта в кошелёк.", "Saved to %s\nKeep this file secret and delete it after importing into your wallet."},
	"enter":     {"\nНажмите Enter, чтобы закрыть окно...", "\nPress Enter to close..."},
	"badchars":  {"%s: символы %s невозможны в адресе Nym. Допустимы только: %s (нет 1, b, i, o). Вместо o — 0, вместо i — l, вместо b — 6 или 8", "%s: characters %s cannot appear in a Nym address. Allowed: %s (no 1, b, i, o). Use 0 for o, l for i, 6 or 8 for b"},
	"toolong":   {"%s: слишком длинно (максимум 32)", "%s: too long (max 32)"},
	"needpat":   {"Укажите шаблон: -prefix, -suffix, -contains или -regex. Справка: -h", "Specify a pattern: -prefix, -suffix, -contains or -regex. Help: -h"},
	"speed":     {"Скорость: %s адресов/с (CPU %s, GPU %s)", "Speed: %s addr/s (CPU %s, GPU %s)"},
	"error":     {"Ошибка: %s", "Error: %s"},
	"sec":       {"с", "s"}, "min": {"мин", "min"}, "hr": {"ч", "h"}, "day": {"дн", "days"}, "yr": {"лет", "years"},
	"forever": {"вечность", "forever"},
}

func tr(k string) string {
	v, ok := cliText[k]
	if !ok {
		return k
	}
	if cliLang == "en" {
		return v[1]
	}
	return v[0]
}

var stdin = bufio.NewReader(os.Stdin)

func readLine(prompt string) string {
	fmt.Print(prompt)
	s, _ := stdin.ReadString('\n')
	return strings.TrimSpace(s)
}

func fmtTime(s float64) string {
	if math.IsInf(s, 0) || math.IsNaN(s) || s > 1e10 {
		return tr("forever")
	}
	t := int64(s)
	switch {
	case t < 60:
		return fmt.Sprintf("%d %s", t, tr("sec"))
	case t < 3600:
		return fmt.Sprintf("%d %s %d %s", t/60, tr("min"), t%60, tr("sec"))
	case t < 86400:
		return fmt.Sprintf("%d %s %d %s", t/3600, tr("hr"), t%3600/60, tr("min"))
	case t < 86400*365:
		return fmt.Sprintf("%.1f %s", s/86400, tr("day"))
	default:
		return fmt.Sprintf("%.1f %s", s/86400/365, tr("yr"))
	}
}

func fmtNum(n float64) string {
	s := strconv.FormatFloat(math.Round(n), 'f', 0, 64)
	var b strings.Builder
	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(' ')
		}
		b.WriteRune(c)
	}
	return b.String()
}

func patternErrText(err error, field string) string {
	if pe, ok := err.(*patternError); ok {
		if pe.TooLong {
			return fmt.Sprintf(tr("toolong"), field)
		}
		return fmt.Sprintf(tr("badchars"), field, strings.Join(pe.Bad, ", "), charset)
	}
	return err.Error()
}

func runCLI() {
	j := Job{}
	var benchmark bool
	var lang string
	device := "both"
	noGPU := false
	flag.StringVar(&j.Prefix, "prefix", "", "start of address after n1 / начало адреса после n1")
	flag.StringVar(&j.Suffix, "suffix", "", "end of address / окончание адреса")
	flag.StringVar(&j.Contains, "contains", "", "substring anywhere / подстрока")
	flag.StringVar(&j.Regex, "regex", "", "regexp on the part after n1 (CPU only)")
	flag.IntVar(&j.Count, "count", 1, "how many addresses / сколько адресов")
	flag.IntVar(&j.CPUThreads, "threads", -1, "CPU threads (default: all, or all-2 with GPU)")
	flag.IntVar(&j.Words, "words", 24, "mnemonic length: 12 or 24")
	flag.StringVar(&j.Mode, "mode", "mnemonic", "mnemonic (Nym Wallet) or key (private key only, fast)")
	flag.StringVar(&j.Path, "path", defaultPath, "derivation path")
	flag.StringVar(&j.Passphrase, "passphrase", "", "BIP39 passphrase (not supported by Nym Wallet)")
	flag.StringVar(&device, "device", "both", "cpu | gpu | both")
	gpusFlag := flag.String("gpus", "", "GPU numbers to use, e.g. 0,1 (default: all discrete)")
	flag.IntVar(&j.TempLimit, "templimit", 85, "pause a GPU at this temperature, °C (0 = off)")
	flag.BoolVar(&noGPU, "nogpu", false, "do not use the GPU (same as -device cpu)")
	flag.StringVar(&lang, "lang", "", "ru | en")
	out := flag.String("out", "", "results file")
	flag.BoolVar(&benchmark, "benchmark", false, "measure speed for 15 s / замер скорости")
	flag.Parse()

	isInteractive := len(os.Args) == 1
	exitCode := 0
	var eng *Engine
	defer func() {
		if r := recover(); r != nil {
			logf("panic: %v\n%s", r, debug.Stack())
			fmt.Printf("\n"+tr("crash")+"\n", r, logPath())
			exitCode = 3
		}
		if eng != nil {
			eng.Shutdown()
		}
		if isInteractive {
			readLine(tr("enter"))
		}
		os.Exit(exitCode)
	}()
	fail := func(msg string) {
		fmt.Printf(tr("error")+"\n", msg)
		exitCode = 1
	}

	if isInteractive {
		fmt.Println("Language / Язык:  1 — Русский   2 — English")
		if readLine("[1]: ") == "2" {
			cliLang = "en"
		}
		fmt.Println()
	} else if lang == "en" || (lang == "" && os.Getenv("LANG") != "" && !strings.HasPrefix(os.Getenv("LANG"), "ru")) {
		cliLang = "en"
	}

	fmt.Printf(tr("title")+"\n", version)
	fmt.Println(tr("community"))
	fmt.Println()
	fmt.Print(tr("prep"))
	initTable()
	if err := selfTest(); err != nil {
		fail(tr("selffail") + ": " + err.Error())
		return
	}
	fmt.Println(tr("prepok"))
	fmt.Println()

	if *out == "" {
		*out = resultsFilePath()
	}
	if noGPU {
		device = "cpu"
	}
	useGPU := device != "cpu"
	eng = NewEngine(*out, wordlistPath())
	gpuDone := make(chan struct{})
	if useGPU {
		go func() { eng.InitGPU(); close(gpuDone) }()
	} else {
		close(gpuDone)
	}

	if isInteractive {
		fmt.Println(tr("mode"))
		fmt.Println(tr("mode1"))
		fmt.Println(tr("mode2"))
		fmt.Println(tr("mode3"))
		fmt.Println(tr("mode3b"))
		switch readLine(tr("modeq")) {
		case "2":
			j.Words = 12
		case "3":
			j.Mode = "key"
		}
		fmt.Println()
		fmt.Println(tr("looks"), charset)
		fmt.Println(tr("looks2"))
		for {
			ask := func(field, prompt string) string {
				for {
					v, err := validatePattern(field, readLine(prompt))
					if err == nil {
						return v
					}
					fmt.Println("  !", patternErrText(err, strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(prompt), ":"))))
				}
			}
			j.Prefix = ask("prefix", tr("qprefix"))
			j.Suffix = ask("suffix", tr("qsuffix"))
			j.Contains = ask("contains", tr("qcontains"))
			if j.Prefix != "" || j.Suffix != "" || j.Contains != "" {
				break
			}
			fmt.Println(tr("needone"))
		}
		if n, err := strconv.Atoi(readLine(tr("qcount"))); err == nil && n > 0 {
			j.Count = n
		}
		fmt.Println()
	} else {
		for _, f := range []struct {
			v    *string
			name string
		}{{&j.Prefix, "-prefix"}, {&j.Suffix, "-suffix"}, {&j.Contains, "-contains"}} {
			v, err := validatePattern(f.name, *f.v)
			if err != nil {
				fail(patternErrText(err, f.name))
				return
			}
			*f.v = v
		}
		j.Regex = strings.ToLower(j.Regex)
		if !benchmark && j.Prefix == "" && j.Suffix == "" && j.Contains == "" && j.Regex == "" {
			fmt.Println(tr("needpat"))
			exitCode = 2
			return
		}
	}
	if benchmark {
		j.Prefix, j.Suffix, j.Contains, j.Regex, j.Count = "zzzzzzzzzzzzzzzzzzzz", "", "", "", 1
	}

	// видеокарта
	if useGPU {
		select {
		case <-gpuDone:
		default:
			fmt.Println(tr("gpuwait"))
			w0 := time.Now()
		wait:
			for {
				select {
				case <-gpuDone:
					break wait
				case <-time.After(5 * time.Second):
					fmt.Printf(tr("gpuwait2")+"\n", fmtTime(time.Since(w0).Seconds()))
				}
			}
		}
		st := eng.Status().GPU
		if st.State == "ready" {
			for _, g := range eng.Status().GPUs {
				fmt.Printf("  GPU #%d %s — %s %s\n", g.Index, g.Name, g.State, g.Error)
			}
			if isInteractive {
				switch readLine(tr("devq")) {
				case "1":
					device = "cpu"
				case "2":
					device = "gpu"
				default:
					device = "both"
				}
			}
		} else {
			fmt.Printf(tr("gpuno")+"\n", st.Error)
			device = "cpu"
		}
	}
	if !useGPU {
		device = "cpu"
	}
	useGPU = device != "cpu"
	j.Device = device
	if *gpusFlag != "" {
		for _, x := range strings.Split(*gpusFlag, ",") {
			if n, err := strconv.Atoi(strings.TrimSpace(x)); err == nil {
				j.GPUs = append(j.GPUs, n)
			}
		}
	}
	if j.CPUThreads < 0 {
		j.CPUThreads = runtime.NumCPU()
		if device == "both" {
			j.CPUThreads = max(1, runtime.NumCPU()-1)
		}
	}

	err := eng.Start(j)
	if pr, ok := err.(*payRequired); ok {
		o := pr.Order
		fmt.Printf(tr("payhdr")+"\n", o.Chars, priceFirstNYM(o.Chars, o.Regex != ""))
		fmt.Printf(tr("payinst")+"\n", o.Total(), payAddress, o.Total(), o.Code)
		fmt.Println(tr("paywait"))
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, os.Interrupt)
		for {
			oo, cerr := eng.CheckPayment(o.Code)
			if cerr != nil {
				fmt.Printf(tr("payerr")+"\n", cerr)
			} else if oo.Paid() {
				fmt.Printf(tr("payok")+"\n\n", oo.PaidTx)
				break
			}
			select {
			case <-sig:
				signal.Stop(sig)
				return
			case <-time.After(15 * time.Second):
			}
		}
		signal.Stop(sig)
		err = eng.Start(j)
	}
	if err != nil {
		fail(patternErrText(err, ""))
		return
	}
	modeDesc := fmt.Sprintf(tr("mmn"), j.Words)
	if j.Mode == "key" {
		modeDesc = tr("mkey")
	}
	gpuDesc := tr("off")
	if eng.Status().GPU.State == "ready" && useGPU {
		gpuDesc = eng.Status().GPU.Name
	}
	threads := j.CPUThreads
	if device == "gpu" {
		threads = 0
	}
	fmt.Printf(tr("running")+"\n", modeDesc, threads, gpuDesc)
	d := jobDifficulty(&j)
	if d > 0 && !benchmark {
		fmt.Printf(tr("diff")+"\n", fmtNum(d))
	}
	fmt.Println(tr("ctrlc"))
	fmt.Println()

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt)
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	shown := 0
	lastLen := 0
	t0 := time.Now()
	clearLine := func() {
		fmt.Print("\r" + strings.Repeat(" ", lastLen) + "\r")
		lastLen = 0
	}
	for {
		st := eng.Status()
		for ; shown < len(st.Found); shown++ {
			f := st.Found[shown]
			clearLine()
			line := strings.Repeat("═", 72)
			fmt.Println(line)
			fmt.Printf(tr("foundn")+"  [%s]\n", shown+1, f.Addr, f.Source)
			if f.Mnemonic != "" {
				fmt.Printf(tr("mn")+"\n", f.Mnemonic)
			}
			fmt.Printf(tr("pk")+"\n", f.Priv)
			fmt.Println(line)
		}
		if !st.Running {
			break
		}
		select {
		case <-sig:
			clearLine()
			fmt.Println(tr("stopped"))
			eng.Stop()
			eng.Wait()
		case <-tick.C:
			if benchmark && time.Since(t0) > 15*time.Second {
				clearLine()
				fmt.Printf(tr("speed")+"\n", fmtNum(st.Rate), fmtNum(st.CPURate), fmtNum(st.GPURate))
				eng.Stop()
				eng.Wait()
				continue
			}
			s := fmt.Sprintf(tr("status"), fmtNum(float64(st.Tried)), fmtNum(st.Rate)) + " | " + fmtTime(st.Elapsed)
			if st.Difficulty > 0 && st.Rate > 0 && !benchmark {
				s += fmt.Sprintf(tr("eta"), fmtTime(math.Ln2*st.Difficulty/st.Rate))
			}
			pad := ""
			if n := lastLen - len([]rune(s)); n > 0 {
				pad = strings.Repeat(" ", n)
			}
			fmt.Print("\r" + s + pad)
			lastLen = len([]rune(s))
		}
	}
	st := eng.Status()
	if st.Error != "" {
		fmt.Printf("\n"+tr("error")+"\n", st.Error)
	}
	if len(st.Found) > 0 {
		fmt.Printf("\n"+tr("saved")+"\n", st.OutFile)
	}
}

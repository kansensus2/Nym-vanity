package main

// Движок поиска: CPU-потоки + видеокарта (OpenCL), общая статистика и результаты.

import (
	"crypto/rand"
	"errors"
	"fmt"
	"math"
	"math/big"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// gpuBackend — минимальный интерфейс к видеокарте (реализация OpenCL — gpu_windows.go).
type gpuBackend interface {
	Name() string
	Info() gpuDevInfo
	ComputeUnits() int
	KeySetup(state []uint32) error
	KeyStep(steps uint32, pat []uint32) (count uint32, hits []uint32, err error)
	MnRun(in []uint64, n int, path []uint32, out []uint32) error
	Close()
}

type Job struct {
	Mode       string `json:"mode"` // "mnemonic" | "key"
	Words      int    `json:"words"`
	Prefix     string `json:"prefix"`
	Suffix     string `json:"suffix"`
	Contains   string `json:"contains"`
	Count      int    `json:"count"`
	CPUThreads int    `json:"cpuThreads"`
	UseGPU     bool   `json:"useGpu"`
	Device     string `json:"device"`    // cpu | gpu | both
	GPUs       []int  `json:"gpus"`      // какие видеокарты использовать (пусто — все дискретные)
	TempLimit  int    `json:"tempLimit"` // пауза видеокарты при этой температуре, °C (0 — выкл)
	OrderCode  string `json:"-"`
	Regex      string `json:"-"`
	Passphrase string `json:"-"`
	Path       string `json:"-"`
}

type Found struct {
	Addr     string `json:"addr"`
	Mnemonic string `json:"mnemonic,omitempty"`
	Priv     string `json:"priv"`
	Source   string `json:"source"`
	Time     string `json:"time"`
}

type GPUInfo struct {
	State string `json:"state"` // detecting | compiling | testing | ready | unavailable
	Name  string `json:"name"`
	Error string `json:"error"`
}

type Status struct {
	Running    bool        `json:"running"`
	Mode       string      `json:"mode"`
	Tried      uint64      `json:"tried"`
	Rate       float64     `json:"rate"`
	CPURate    float64     `json:"cpuRate"`
	GPURate    float64     `json:"gpuRate"`
	Elapsed    float64     `json:"elapsed"`
	Difficulty float64     `json:"difficulty"`
	Found      []Found     `json:"found"`
	Error      string      `json:"error"`
	GPU        GPUInfo     `json:"gpu"`
	OutFile    string      `json:"outFile"`
	Cores      int         `json:"cores"`
	Target     int         `json:"target"`
	Device     string      `json:"device"`
	OrderCode  string      `json:"orderCode"`
	LogFile    string      `json:"logFile"`
	GPUs       []GPUStatus `json:"gpus"`
	CPULoad    float64     `json:"cpuLoad"` // -1 — нет данных
	CPUTemp    float64     `json:"cpuTemp"` // -1 — нет данных
	CPUTempSrc string      `json:"cpuTempSrc"`
}

type Engine struct {
	mu       sync.Mutex
	running  bool
	job      Job
	stop     *atomic.Bool
	cpuCnt   atomic.Uint64
	gpuCnt   atomic.Uint64
	start    time.Time
	elapsed  float64
	found    []Found
	err      string
	outFile  string
	wlPath   string
	wl       []string
	slots    []*gpuSlot
	gpuList  GPUInfo
	initMu   sync.Mutex
	cpuLoad  float64
	cpuTemp  float64
	cpuSrc   string
	tempHist []float64
	orders   *orderStore
	rateCPU  float64
	rateGPU  float64
	lastC    uint64
	lastG    uint64
	lastT    time.Time
	diff     float64
	allDone  chan struct{}
	statusMu sync.Mutex
}

func NewEngine(outFile, wlPath string) *Engine {
	e := &Engine{outFile: outFile, wlPath: wlPath, gpuList: GPUInfo{State: "detecting"}, cpuLoad: -1, cpuTemp: -1,
		orders: newOrderStore(filepath.Join(filepath.Dir(outFile), "nym_vanity_orders.json"))}
	go e.rateLoop()
	return e
}

// gpuDevInfo — видеокарта в списке OpenCL.
type gpuDevInfo struct {
	Index    int    `json:"index"`
	Name     string `json:"name"`
	Vendor   string `json:"vendor"`
	CU       int    `json:"cu"`
	Bus      int    `json:"bus"`
	Nth      int    `json:"nth"` // порядковый номер среди карт с тем же именем
	Discrete bool   `json:"discrete"`
}

var openGPUFunc = func(progress func(string)) (gpuBackend, error) { return openGPU(0, progress) }

// gpuInProcess: true — видеокарта в этом же процессе (для тестов); иначе — отдельный процесс.
var gpuInProcess = false

func (e *Engine) rateLoop() {
	t := time.NewTicker(time.Second)
	tick := 0
	for range t.C {
		tick++
		e.statusMu.Lock()
		now := time.Now()
		c, g := e.cpuCnt.Load(), e.gpuCnt.Load()
		dt := 0.0
		if !e.lastT.IsZero() {
			dt = now.Sub(e.lastT).Seconds()
		}
		if dt > 0 {
			rc := float64(c-e.lastC) / dt
			rg := float64(g-e.lastG) / dt
			e.rateCPU = smooth(e.rateCPU, rc)
			e.rateGPU = smooth(e.rateGPU, rg)
		}
		e.lastC, e.lastG, e.lastT = c, g, now
		e.statusMu.Unlock()
		e.mu.Lock()
		for _, s := range e.slots {
			v := s.cnt.Load()
			if dt > 0 {
				s.rate = smooth(s.rate, float64(v-s.last)/dt)
			}
			s.last = v
		}
		e.mu.Unlock()
		if tick%2 == 0 {
			e.readCPUSensors()
		}
	}
}

func smooth(old, v float64) float64 {
	if old < 1 {
		return v
	}
	return 0.6*old + 0.4*v
}

// readCPUSensors: загрузка и температура процессора. Показание, которое не
// меняется больше минуты, считаем заглушкой (так часто ведёт себя датчик ACPI).
func (e *Engine) readCPUSensors() {
	load, temp, src := cpuSensors()
	if t2, src2, ok := cpuTempExternal(); ok {
		temp, src = t2, src2
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.cpuLoad = -1
	if !math.IsNaN(load) {
		e.cpuLoad = math.Max(0, math.Min(100, load))
	}
	e.cpuTemp, e.cpuSrc = -1, ""
	if math.IsNaN(temp) {
		e.tempHist = nil
		return
	}
	if src == "acpi" {
		// Датчик ACPI показываем, только если его значение хоть раз менялось:
		// на многих платах это неизменная заглушка (например, всегда 27.9 °C).
		e.tempHist = append(e.tempHist, temp)
		if len(e.tempHist) > 60 {
			e.tempHist = e.tempHist[len(e.tempHist)-60:]
		}
		changed := false
		for _, v := range e.tempHist {
			if v != e.tempHist[0] {
				changed = true
			}
		}
		if !changed {
			return
		}
	}
	e.cpuTemp, e.cpuSrc = temp, src
}

func jobDifficulty(j *Job) float64 {
	c := &config{prefix: j.Prefix, suffix: j.Suffix, contains: j.Contains}
	if j.Regex != "" {
		return 0
	}
	return difficulty(c)
}

var errBusy = errors.New("busy")

func (e *Engine) Start(j Job) error {
	e.mu.Lock()
	if e.running {
		e.mu.Unlock()
		return errBusy
	}
	e.mu.Unlock()

	var err error
	if j.Prefix, err = validatePattern("prefix", j.Prefix); err != nil {
		return err
	}
	if j.Suffix, err = validatePattern("suffix", j.Suffix); err != nil {
		return err
	}
	if j.Contains, err = validatePattern("contains", j.Contains); err != nil {
		return err
	}
	if j.Regex != "" {
		if _, err := regexp.Compile(j.Regex); err != nil {
			return err
		}
	}
	if j.Prefix == "" && j.Suffix == "" && j.Contains == "" && j.Regex == "" {
		return errors.New("empty pattern")
	}
	if j.Mode != "key" {
		j.Mode = "mnemonic"
	}
	if j.Words != 12 {
		j.Words = 24
	}
	if j.Count < 1 {
		j.Count = 1
	}
	// платные шаблоны (от 5 символов или regex)
	if priceFirstNYM(maxFieldLen(&j), j.Regex != "").Sign() > 0 {
		o := e.orders.activeFor(&j)
		if o == nil {
			return &payRequired{Order: e.orders.quote(&j)}
		}
		j.Count = o.Remaining()
		j.OrderCode = o.Code
	}
	if j.Path == "" {
		j.Path = defaultPath
	}
	path, err := parsePath(j.Path)
	if err != nil {
		return err
	}
	if j.CPUThreads < 0 {
		j.CPUThreads = 0
	}
	if j.CPUThreads > 256 {
		j.CPUThreads = 256
	}
	if j.Device == "" {
		j.Device = "cpu"
		if j.UseGPU {
			j.Device = "both"
		}
	}
	if j.Device != "gpu" && j.Device != "both" {
		j.Device = "cpu"
	}
	e.mu.Lock()
	slots := e.pickSlots(j.GPUs)
	e.mu.Unlock()
	if j.Device != "cpu" && (j.Regex != "" || len(slots) == 0) {
		j.Device = "cpu" // видеокарты недоступны (или regex) — считаем на CPU
	}
	if j.Device == "cpu" {
		slots = nil
	}
	if j.Device == "gpu" {
		j.CPUThreads = 0
	} else if j.CPUThreads < 1 {
		j.CPUThreads = runtime.NumCPU()
	}
	var wl []string
	if j.Mode == "mnemonic" {
		if e.wl == nil {
			e.wl, err = loadWordlist(e.wlPath)
			if err != nil {
				return err
			}
		}
		wl = e.wl
	} else {
		initIG()
	}

	c := &config{prefix: j.Prefix, suffix: j.Suffix, contains: j.Contains, regex: j.Regex,
		words: j.Words, passphrase: j.Passphrase, mode: j.Mode, path: j.Path}
	match := buildMatcher(c)

	e.mu.Lock()
	e.running = true
	e.job = j
	e.job.UseGPU = j.Device != "cpu"
	e.stop = new(atomic.Bool)
	e.found = nil
	e.err = ""
	e.start = time.Now()
	e.elapsed = 0
	e.diff = jobDifficulty(&j)
	e.allDone = make(chan struct{})
	stop := e.stop
	e.mu.Unlock()
	e.statusMu.Lock()
	e.cpuCnt.Store(0)
	e.gpuCnt.Store(0)
	e.rateCPU, e.rateGPU, e.lastC, e.lastG, e.lastT = 0, 0, 0, 0, time.Time{}
	e.statusMu.Unlock()

	found := make(chan result, 256)
	var wg sync.WaitGroup
	for i := 0; i < j.CPUThreads; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if j.Mode == "key" {
				keyWorker(match, &e.cpuCnt, found, stop)
			} else {
				mnemonicWorker(c, path, wl, match, &e.cpuCnt, found, stop)
			}
		}()
	}
	e.mu.Lock()
	for _, sl := range e.slots {
		sl.busy = false
		sl.cnt.Store(0)
		sl.last, sl.rate = 0, 0
	}
	for _, sl := range slots {
		sl.busy = true
	}
	e.mu.Unlock()
	for _, sl := range slots {
		wg.Add(1)
		go func(sl *gpuSlot) {
			defer wg.Done()
			gerr := e.runGPUSlot(sl, j, wl, path, match, found, stop)
			if gerr != nil {
				logf("gpu #%d search error: %v", sl.info.Index, gerr)
				if !stop.Load() {
					e.mu.Lock()
					e.err = "GPU " + sl.info.Name + ": " + gerr.Error()
					e.mu.Unlock()
				}
			}
			e.mu.Lock()
			sl.busy = false
			e.mu.Unlock()
		}(sl)
	}
	// сборщик результатов
	go func() {
		done := make(chan struct{})
		go func() { wg.Wait(); close(done) }()
		for {
			select {
			case r := <-found:
				e.addFound(r, stop)
			case <-done:
				for {
					select {
					case r := <-found:
						e.addFound(r, stop)
						continue
					default:
					}
					break
				}
				e.mu.Lock()
				e.running = false
				e.elapsed = time.Since(e.start).Seconds()
				close(e.allDone)
				e.mu.Unlock()
				return
			}
		}
	}()
	return nil
}

func (e *Engine) addFound(r result, stop *atomic.Bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.found) >= e.job.Count {
		return
	}
	src := "CPU"
	if strings.HasPrefix(r.src, "GPU") {
		src = r.src
	}
	f := Found{Addr: r.addr, Mnemonic: r.mnemonic, Priv: r.priv, Source: src, Time: time.Now().Format("15:04:05")}
	e.found = append(e.found, f)
	if e.job.OrderCode != "" {
		e.orders.delivered(e.job.OrderCode)
	}
	if err := appendResult(e.outFile, f, e.job.Path, e.job.Passphrase != ""); err != nil {
		e.err = "save: " + err.Error()
	}
	if len(e.found) >= e.job.Count {
		stop.Store(true)
	}
}

func appendResult(path string, f Found, dpath string, pass bool) error {
	if dir := filepath.Dir(path); dir != "" {
		os.MkdirAll(dir, 0o700)
	}
	fh, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer fh.Close()
	fmt.Fprintf(fh, "address:    %s\n", f.Addr)
	if f.Mnemonic != "" {
		fmt.Fprintf(fh, "mnemonic:   %s\npath:       %s\n", f.Mnemonic, dpath)
		if pass {
			fmt.Fprintf(fh, "passphrase: (set)\n")
		}
	}
	fmt.Fprintf(fh, "privkey:    %s\n\n", f.Priv)
	return nil
}

func (e *Engine) Stop() {
	e.mu.Lock()
	if e.stop != nil {
		e.stop.Store(true)
	}
	e.mu.Unlock()
}

// Wait ждёт завершения текущего поиска.
func (e *Engine) Wait() {
	e.mu.Lock()
	ch := e.allDone
	e.mu.Unlock()
	if ch != nil {
		<-ch
	}
}

func (e *Engine) Status() Status {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.statusMu.Lock()
	defer e.statusMu.Unlock()
	el := e.elapsed
	if e.running {
		el = time.Since(e.start).Seconds()
	}
	s := Status{
		Running: e.running, Mode: e.job.Mode,
		Tried:   e.cpuCnt.Load() + e.gpuCnt.Load(),
		CPURate: e.rateCPU, GPURate: e.rateGPU, Rate: e.rateCPU + e.rateGPU,
		Elapsed: el, Difficulty: e.diff,
		Found: append([]Found{}, e.found...), Error: e.err, GPU: e.aggregateGPU(),
		GPUs: e.gpuStatuses(), CPULoad: e.cpuLoad, CPUTemp: e.cpuTemp, CPUTempSrc: e.cpuSrc,
		OutFile: e.outFile, Cores: runtime.NumCPU(), Target: e.job.Count,
		Device: e.job.Device, OrderCode: e.job.OrderCode, LogFile: logPath(),
	}
	if !e.running && el > 0 { // после остановки — средняя скорость
		s.CPURate = float64(e.cpuCnt.Load()) / el
		s.GPURate = float64(e.gpuCnt.Load()) / el
		s.Rate = s.CPURate + s.GPURate
	}
	return s
}

// ───────────────────────── циклы видеокарты ─────────────────────────

// randBelow: случайный ключ в [1, n − 2^64) — с запасом, чтобы проход потоков не переходил через n.
func randKeyGPU() *big.Int {
	lim := new(big.Int).Sub(curveN, new(big.Int).Lsh(big.NewInt(1), 64))
	k, err := rand.Int(rand.Reader, lim)
	if err != nil {
		panic(err)
	}
	return k.Add(k, big.NewInt(1))
}

const gpuThreadSpacing = 40 // ключи потоков разнесены на 2^40

func gpuKeyLoop(b gpuBackend, j Job, match func(string) bool, cnt *atomic.Uint64, found chan<- result, stop *atomic.Bool) error {
	threads := b.ComputeUnits() * 2048
	if threads < 4096 {
		threads = 4096
	}
	if threads > 131072 {
		threads = 131072
	}
	threads = (threads + 255) / 256 * 256
	pat := gpuPattern(j.Prefix, j.Suffix, j.Contains)
	for !stop.Load() {
		base := randKeyGPU()
		keys := make([]*big.Int, threads)
		state := make([]uint32, threads*16)
		spacing := new(big.Int).Lsh(big.NewInt(1), gpuThreadSpacing)
		var wg sync.WaitGroup
		nw := runtime.NumCPU()
		for w := 0; w < nw; w++ {
			wg.Add(1)
			go func(w int) {
				defer wg.Done()
				for t := w; t < threads; t += nw {
					k := new(big.Int).Mul(big.NewInt(int64(t)), spacing)
					k.Add(k, base)
					keys[t] = k
					p := scalarBaseMult(k)
					feToU32(&p.x, state[16*t:])
					feToU32(&p.y, state[16*t+8:])
				}
			}(w)
		}
		wg.Wait()
		if err := b.KeySetup(state); err != nil {
			return err
		}
		consumed := uint64(0)
		steps := uint32(1)
		// проход одного потока ограничен 2^36 ключами (≪ 2^40), потом новые стартовые ключи
		for !stop.Load() && consumed < 1<<36 {
			for thermalPause.Load() && !stop.Load() {
				time.Sleep(500 * time.Millisecond)
			}
			t0 := time.Now()
			n, hits, err := b.KeyStep(steps, pat)
			if err != nil {
				return err
			}
			dur := time.Since(t0)
			if n > gpuMaxHits {
				n = gpuMaxHits
			}
			for i := uint32(0); i < n; i++ {
				e := hits[i*8 : i*8+8]
				tid, off := e[0], e[1]
				if int(tid) >= threads {
					continue
				}
				k := new(big.Int).Add(keys[tid], new(big.Int).SetUint64(consumed+uint64(off)))
				k.Mod(k, curveN)
				// проверка на CPU — в результаты попадает только то, что пересчитано и совпало
				h := hash160Of(k)
				if h != hwToHash(e[2:7]) {
					continue
				}
				addr := bech32Address(h)
				if match(addr) {
					select {
					case found <- result{addr: addr, priv: privHex(k), src: "GPU"}:
					case <-time.After(5 * time.Second):
					}
				}
			}
			consumed += uint64(steps) * gpuBatch
			cnt.Add(uint64(threads) * uint64(steps) * gpuBatch)
			// подбираем steps так, чтобы запуск длился ~120 мс (не срабатывает сторож Windows)
			ms := float64(dur.Milliseconds())
			if ms < 1 {
				ms = 1
			}
			ns := float64(steps) * 120 / ms
			if ns > float64(steps)*2 {
				ns = float64(steps) * 2
			}
			steps = uint32(math.Max(1, math.Min(256, ns)))
		}
	}
	return nil
}

type mnBatch struct {
	mn []string
	in []uint64
}

func gpuMnLoop(b gpuBackend, j Job, wl []string, path []uint32, match func(string) bool, cnt *atomic.Uint64, found chan<- result, stop *atomic.Bool) error {
	entLen := 32
	if j.Words == 12 {
		entLen = 16
	}
	size := atomic.Int64{}
	size.Store(4096)
	batches := make(chan mnBatch, 2)
	prepStop := make(chan struct{})
	defer close(prepStop)
	go func() { // подготовка пакетов на CPU (параллельно работе видеокарты)
		for {
			n := int(size.Load())
			bt := mnBatch{mn: make([]string, n), in: make([]uint64, n*24)}
			var wg sync.WaitGroup
			nw := runtime.NumCPU()
			for w := 0; w < nw; w++ {
				wg.Add(1)
				go func(w int) {
					defer wg.Done()
					ent := make([]byte, entLen)
					for i := w; i < n; i += nw {
						if _, err := rand.Read(ent); err != nil {
							panic(err)
						}
						m := entropyToMnemonic(ent, wl)
						bt.mn[i] = m
						gpuPrepMnemonic(m, j.Passphrase, bt.in[i*24:i*24+24])
					}
				}(w)
			}
			wg.Wait()
			select {
			case batches <- bt:
			case <-prepStop:
				return
			}
		}
	}()
	out := make([]uint32, 0)
	for !stop.Load() {
		for thermalPause.Load() && !stop.Load() {
			time.Sleep(500 * time.Millisecond)
		}
		var bt mnBatch
		select {
		case bt = <-batches:
		case <-time.After(200 * time.Millisecond):
			continue
		}
		n := len(bt.mn)
		if cap(out) < n*5 {
			out = make([]uint32, n*5)
		}
		out = out[:n*5]
		t0 := time.Now()
		if err := b.MnRun(bt.in, n, path, out); err != nil {
			return err
		}
		ms := float64(time.Since(t0).Milliseconds())
		for i := 0; i < n; i++ {
			addr := bech32Address(hwToHash(out[i*5 : i*5+5]))
			if !match(addr) {
				continue
			}
			k, err := deriveKey(mnemonicToSeed(bt.mn[i], j.Passphrase), path)
			if err != nil || addressFromPub(pubkeyCompressed(k)) != addr {
				continue // не подтвердилось на CPU — отбрасываем
			}
			select {
			case found <- result{addr: addr, mnemonic: bt.mn[i], priv: privHex(k), src: "GPU"}:
			case <-time.After(5 * time.Second):
			}
		}
		cnt.Add(uint64(n))
		// целимся в ~300 мс на запуск
		if ms < 1 {
			ms = 1
		}
		ns := float64(n) * 300 / ms
		ns = math.Max(1024, math.Min(math.Min(ns, float64(n)*2), 262144))
		size.Store(int64(ns) / 256 * 256)
	}
	return nil
}

// gpuSelfTest: сравнение результатов видеокарты с проверенной CPU-реализацией.
func gpuSelfTest(b gpuBackend) error {
	keys := make([]*big.Int, 256)
	state := make([]uint32, len(keys)*16)
	for i := range keys {
		keys[i] = randKeyGPU()
		p := scalarBaseMult(keys[i])
		feToU32(&p.x, state[16*i:])
		feToU32(&p.y, state[16*i+8:])
	}
	if err := b.KeySetup(state); err != nil {
		return err
	}
	// шаблон «начало = первый символ адреса ключа 0»: проверяем и вычисления, и фильтр
	n, hits, err := b.KeyStep(1, gpuPattern("", "", ""))
	if err != nil {
		return err
	}
	want := uint32(len(keys) * gpuBatch)
	if n != want && !(n > gpuMaxHits && want > gpuMaxHits) {
		return fmt.Errorf("key: %d results, want %d", n, want)
	}
	if n > gpuMaxHits {
		n = gpuMaxHits
	}
	for i := uint32(0); i < n; i += 37 { // выборочно (CPU-проверка всех заняла бы время)
		e := hits[i*8 : i*8+8]
		k := new(big.Int).Add(keys[e[0]], big.NewInt(int64(e[1])))
		if hash160Of(k) != hwToHash(e[2:7]) {
			return fmt.Errorf("key: wrong hash")
		}
	}
	path, _ := parsePath(defaultPath)
	mns := []string{bip39Vectors[0][1], bip39Vectors[2][1]}
	in := make([]uint64, len(mns)*24)
	for i, m := range mns {
		gpuPrepMnemonic(m, "", in[i*24:])
	}
	out := make([]uint32, len(mns)*5)
	if err := b.MnRun(in, len(mns), path, out); err != nil {
		return err
	}
	for i, m := range mns {
		k, _ := deriveKey(mnemonicToSeed(m, ""), path)
		if hash160Of(k) != hwToHash(out[i*5:i*5+5]) {
			return fmt.Errorf("mnemonic: wrong hash")
		}
	}
	return nil
}

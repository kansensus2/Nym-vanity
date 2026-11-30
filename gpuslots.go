package main

// Несколько видеокарт: у каждой свой «слот» и свой дочерний процесс.
// Сбой одной карты не мешает остальным и процессору.

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type gpuSlot struct {
	info    gpuDevInfo
	state   GPUInfo
	proc    *gpuProc
	run     *gpuRun
	backend gpuBackend // только для тестов (видеокарта в этом же процессе)
	cnt     atomic.Uint64
	last    uint64
	rate    float64
	sensor  gpuSensor
	paused  bool
	lite    bool
	busy    bool // занята текущим поиском
}

// GPUStatus — состояние одной видеокарты для интерфейса.
type GPUStatus struct {
	Index    int     `json:"index"`
	Name     string  `json:"name"`
	State    string  `json:"state"`
	Error    string  `json:"error"`
	Discrete bool    `json:"discrete"`
	Rate     float64 `json:"rate"`
	Temp     int     `json:"temp"`
	Util     int     `json:"util"`
	Power    int     `json:"power"`
	Fan      int     `json:"fan"`
	Paused   bool    `json:"paused"`
	Active   bool    `json:"active"`
}

// aggregateGPU — общее состояние для заголовка и консольной версии.
func (e *Engine) aggregateGPU() GPUInfo {
	if len(e.slots) == 0 {
		return e.gpuList
	}
	var names []string
	var errs []string
	pending := false
	for _, s := range e.slots {
		switch s.state.State {
		case "ready":
			names = append(names, s.state.Name)
		case "unavailable":
			errs = append(errs, s.info.Name+": "+s.state.Error)
		default:
			pending = true
		}
	}
	if len(names) > 0 {
		n := names[0]
		if len(names) > 1 {
			n = fmt.Sprintf("%d × GPU (%s)", len(names), strings.Join(names, ", "))
		}
		return GPUInfo{State: "ready", Name: n}
	}
	if pending {
		st := "detecting"
		for _, s := range e.slots {
			if s.state.State == "compiling" || s.state.State == "testing" {
				st = s.state.State
			}
		}
		return GPUInfo{State: st}
	}
	return GPUInfo{State: "unavailable", Error: strings.Join(errs, "; ")}
}

func (e *Engine) gpuStatuses() []GPUStatus {
	var out []GPUStatus
	for _, s := range e.slots {
		g := GPUStatus{Index: s.info.Index, Name: s.info.Name, State: s.state.State, Error: s.state.Error,
			Discrete: s.info.Discrete, Rate: s.rate, Temp: s.sensor.Temp, Util: s.sensor.Util,
			Power: s.sensor.Power, Fan: s.sensor.Fan, Paused: s.paused, Active: s.busy}
		if !e.running {
			g.Rate = 0
		}
		out = append(out, g)
	}
	return out
}

// InitGPU: поиск видеокарт, компиляция и самопроверка на каждой. Возвращается,
// когда все карты готовы или признаны недоступными.
func (e *Engine) InitGPU() {
	e.initMu.Lock()
	defer e.initMu.Unlock()
	e.mu.Lock()
	if e.running {
		e.mu.Unlock()
		return
	}
	for _, s := range e.slots { // закрываем старые процессы (повторная попытка)
		if s.proc != nil {
			s.proc.stdin.Close()
			go func(p *gpuProc) {
				select {
				case <-p.dead:
				case <-time.After(3 * time.Second):
					p.kill()
				}
			}(s.proc)
		}
	}
	e.slots = nil
	e.gpuList = GPUInfo{State: "detecting"}
	e.mu.Unlock()

	if gpuInProcess {
		e.initInProcess()
		return
	}
	devs, err := e.listDevicesProc()
	if err != nil {
		logf("gpu list: %v", err)
		e.mu.Lock()
		e.gpuList = GPUInfo{State: "unavailable", Error: err.Error()}
		e.mu.Unlock()
		return
	}
	e.mu.Lock()
	for _, d := range devs {
		e.slots = append(e.slots, &gpuSlot{info: d, state: GPUInfo{State: "detecting", Name: d.Name},
			sensor: gpuSensor{-1, -1, -1, -1}})
	}
	slots := append([]*gpuSlot{}, e.slots...)
	e.mu.Unlock()
	for _, s := range slots {
		go e.initSlot(s)
	}
	for {
		time.Sleep(100 * time.Millisecond)
		e.mu.Lock()
		done := true
		for _, s := range slots {
			if s.state.State != "ready" && s.state.State != "unavailable" {
				done = false
			}
		}
		e.mu.Unlock()
		if done {
			for _, s := range slots {
				logf("gpu #%d %s: %s %s", s.info.Index, s.info.Name, s.state.State, s.state.Error)
			}
			return
		}
	}
}

func (e *Engine) initInProcess() {
	b, err := openGPUFunc(func(string) {})
	if err == nil {
		if err = gpuSelfTest(b); err != nil {
			b.Close()
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if err != nil {
		e.gpuList = GPUInfo{State: "unavailable", Error: err.Error()}
		return
	}
	info := b.Info()
	if info.Name == "" {
		info.Name = b.Name()
	}
	e.slots = []*gpuSlot{{info: info, backend: b, state: GPUInfo{State: "ready", Name: b.Name()}, sensor: gpuSensor{-1, -1, -1, -1}}}
}

// listDevicesProc перечисляет видеокарты в отдельном процессе (драйвер может упасть).
func (e *Engine) listDevicesProc() ([]gpuDevInfo, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(exe, "--gpu-list")
	hideChild(cmd)
	stderr := &tailBuf{}
	cmd.Stderr = stderr
	type res struct {
		out []byte
		err error
	}
	ch := make(chan res, 1)
	go func() {
		o, err := cmd.Output()
		ch <- res{o, err}
	}()
	select {
	case r := <-ch:
		var ev gpuEv
		for _, line := range strings.Split(string(r.out), "\n") {
			if json.Unmarshal([]byte(line), &ev) == nil && (ev.Ev == "devices" || ev.Ev == "error") {
				break
			}
		}
		if ev.Ev == "devices" && len(ev.Devices) > 0 {
			return ev.Devices, nil
		}
		if ev.Ev == "error" {
			return nil, errors.New(ev.Error)
		}
		return nil, errors.New(crashText(r.err, stderr.String()))
	case <-time.After(60 * time.Second):
		if cmd.Process != nil {
			cmd.Process.Kill()
		}
		return nil, errors.New("GPU detection timed out. Log: " + logPath())
	}
}

func (e *Engine) initSlot(sl *gpuSlot) {
	e.mu.Lock()
	lite := sl.lite
	e.mu.Unlock()
	exe, err := os.Executable()
	if err != nil {
		e.setSlot(sl, GPUInfo{State: "unavailable", Error: err.Error()})
		return
	}
	args := []string{"--gpu-worker", "--device", fmt.Sprint(sl.info.Index)}
	if lite {
		args = append(args, "--lite")
	}
	cmd := exec.Command(exe, args...)
	hideChild(cmd)
	p := &gpuProc{cmd: cmd, stderr: &tailBuf{}, dead: make(chan struct{})}
	cmd.Stderr = p.stderr
	stdout, err1 := cmd.StdoutPipe()
	stdin, err2 := cmd.StdinPipe()
	if err1 != nil || err2 != nil {
		e.setSlot(sl, GPUInfo{State: "unavailable", Error: "pipe error"})
		return
	}
	p.stdin = stdin
	if err := cmd.Start(); err != nil {
		e.setSlot(sl, GPUInfo{State: "unavailable", Error: err.Error()})
		return
	}
	logf("gpu #%d worker started pid %d (lite=%v)", sl.info.Index, cmd.Process.Pid, lite)
	p.lastEv.Store(time.Now().UnixNano())
	e.mu.Lock()
	sl.proc = p
	sl.state = GPUInfo{State: "detecting", Name: sl.info.Name}
	e.mu.Unlock()

	ready := make(chan struct{})
	var readyOnce sync.Once
	go func() {
		select {
		case <-ready:
		case <-p.dead:
		case <-time.After(gpuInitTimeout):
			logf("gpu #%d init timeout — killing worker", sl.info.Index)
			e.setSlot(sl, GPUInfo{State: "unavailable", Name: sl.info.Name, Error: "GPU initialization timed out. Log: " + logPath()})
			p.kill()
		}
	}()

	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	var lastErr string
	for sc.Scan() {
		var ev gpuEv
		if json.Unmarshal(sc.Bytes(), &ev) != nil {
			continue
		}
		if (ev.Ev != "count" || ev.N > 0) && ev.Ev != "stats" {
			p.lastEv.Store(time.Now().UnixNano())
		}
		e.mu.Lock()
		run := sl.run
		switch ev.Ev {
		case "state":
			if sl.state.State != "ready" {
				sl.state.State = ev.State
			}
		case "ready":
			sl.state = GPUInfo{State: "ready", Name: ev.Name}
			readyOnce.Do(func() { close(ready) })
		case "error":
			lastErr = ev.Error
			if sl.state.State != "ready" {
				sl.state = GPUInfo{State: "unavailable", Name: sl.info.Name, Error: ev.Error}
			} else if run != nil {
				run.err = ev.Error
			}
		case "stats":
			if ev.Sensor != nil {
				sl.sensor = *ev.Sensor
			}
			sl.paused = ev.Paused
			if ev.Paused { // пауза из-за перегрева — это не зависание
				p.lastEv.Store(time.Now().UnixNano())
			}
		case "count":
			if run != nil {
				sl.cnt.Add(ev.N)
				e.gpuCnt.Add(ev.N)
			}
		case "done":
			if run != nil {
				run.finish()
			}
		}
		e.mu.Unlock()
		if ev.Ev == "found" && run != nil {
			go e.verifyGPUFound(run, ev)
		}
	}
	err = cmd.Wait()
	close(p.dead)
	msg := crashText(err, p.stderr.String())
	if err == nil && lastErr != "" {
		msg = lastErr
	}
	logf("gpu #%d worker exited: %v; stderr: %q", sl.info.Index, err, p.stderr.String())
	e.mu.Lock()
	if sl.proc == p {
		sl.proc = nil
	}
	sl.sensor = gpuSensor{-1, -1, -1, -1}
	sl.paused = false
	// упал до готовности — один раз пробуем облегчённое ядро
	if err != nil && !lite && sl.state.State != "ready" && sl.state.Error == "" {
		sl.lite = true
		sl.state = GPUInfo{State: "compiling", Name: sl.info.Name}
		e.mu.Unlock()
		logf("gpu #%d: retrying with lite kernel", sl.info.Index)
		e.initSlot(sl)
		return
	}
	if sl.state.State != "unavailable" || sl.state.Error == "" {
		sl.state = GPUInfo{State: "unavailable", Name: sl.info.Name, Error: msg}
	}
	if sl.run != nil {
		if sl.run.err == "" {
			sl.run.err = msg
		}
		sl.run.finish()
	}
	e.mu.Unlock()
}

func (e *Engine) setSlot(sl *gpuSlot, g GPUInfo) {
	e.mu.Lock()
	if g.Name == "" {
		g.Name = sl.info.Name
	}
	sl.state = g
	e.mu.Unlock()
}

// verifyGPUFound: каждую находку видеокарты пересчитываем на CPU.
func (e *Engine) verifyGPUFound(run *gpuRun, ev gpuEv) {
	var k *big.Int
	if ev.Mnemonic != "" {
		var err error
		k, err = deriveKey(mnemonicToSeed(ev.Mnemonic, run.job.Passphrase), run.path)
		if err != nil {
			return
		}
	} else {
		var ok bool
		k, ok = new(big.Int).SetString(ev.Priv, 16)
		if !ok {
			return
		}
	}
	addr := addressFromPub(pubkeyCompressed(k))
	if addr != ev.Addr || !run.match(addr) {
		logf("gpu result rejected by CPU check: %s", ev.Addr)
		return
	}
	select {
	case run.found <- result{addr: addr, mnemonic: ev.Mnemonic, priv: privHex(k), src: run.label}:
	case <-run.done:
	case <-time.After(5 * time.Second):
	}
}

// runGPUSlot выполняет поиск на одной видеокарте до остановки.
func (e *Engine) runGPUSlot(sl *gpuSlot, j Job, wl []string, path []uint32, match func(string) bool, found chan<- result, stop *atomic.Bool) error {
	if sl.backend != nil { // тесты: видеокарта в этом же процессе
		var cnt atomic.Uint64
		done := make(chan struct{})
		go func() {
			t := time.NewTicker(200 * time.Millisecond)
			defer t.Stop()
			for {
				select {
				case <-done:
					n := cnt.Swap(0)
					sl.cnt.Add(n)
					e.gpuCnt.Add(n)
					return
				case <-t.C:
					n := cnt.Swap(0)
					sl.cnt.Add(n)
					e.gpuCnt.Add(n)
				}
			}
		}()
		defer close(done)
		if j.Mode == "key" {
			return gpuKeyLoop(sl.backend, j, match, &cnt, found, stop)
		}
		return gpuMnLoop(sl.backend, j, wl, path, match, &cnt, found, stop)
	}
	e.mu.Lock()
	p := sl.proc
	if p == nil || sl.state.State != "ready" {
		e.mu.Unlock()
		return errors.New("GPU is not ready")
	}
	label := "GPU"
	if len(e.slots) > 1 {
		label = fmt.Sprintf("GPU %d", sl.info.Index+1)
	}
	run := &gpuRun{label: label, found: found, match: match, job: j, path: path, done: make(chan struct{})}
	sl.run = run
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		if sl.run == run {
			sl.run = nil
		}
		e.mu.Unlock()
	}()
	p.lastEv.Store(time.Now().UnixNano())
	err := p.send(gpuReq{Op: "run", Job: &gpuJob{Mode: j.Mode, Words: j.Words, Prefix: j.Prefix, Suffix: j.Suffix,
		Contains: j.Contains, Passphrase: j.Passphrase, Path: j.Path, TempLimit: j.TempLimit}})
	if err != nil {
		return err
	}
	t := time.NewTicker(500 * time.Millisecond)
	defer t.Stop()
	stopSent := time.Time{}
	for {
		select {
		case <-run.done:
			e.mu.Lock()
			msg := run.err
			e.mu.Unlock()
			if msg != "" {
				return errors.New(msg)
			}
			return nil
		case <-t.C:
			if stop.Load() && stopSent.IsZero() {
				p.send(gpuReq{Op: "stop"})
				stopSent = time.Now()
			}
			if !stopSent.IsZero() && time.Since(stopSent) > 15*time.Second {
				logf("gpu #%d worker did not stop — killing", sl.info.Index)
				p.kill()
			}
			if time.Since(time.Unix(0, p.lastEv.Load())) > gpuStallTimeout {
				logf("gpu #%d worker stalled — killing", sl.info.Index)
				e.mu.Lock()
				run.err = "GPU stopped responding (driver hang?). Log: " + logPath()
				e.mu.Unlock()
				p.kill()
			}
		}
	}
}

// Shutdown завершает все GPU-процессы.
func (e *Engine) Shutdown() {
	e.Stop()
	e.mu.Lock()
	slots := append([]*gpuSlot{}, e.slots...)
	e.mu.Unlock()
	for _, s := range slots {
		if s.backend != nil {
			s.backend.Close()
		}
		if p := s.proc; p != nil {
			p.stdin.Close()
			select {
			case <-p.dead:
			case <-time.After(3 * time.Second):
				p.kill()
			}
		}
	}
}

// RetryGPU — повторный поиск/запуск видеокарт.
func (e *Engine) RetryGPU() {
	e.mu.Lock()
	ok := !e.running
	e.mu.Unlock()
	if ok {
		go e.InitGPU()
	}
}

func (e *Engine) GPUReady() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, s := range e.slots {
		if s.state.State == "ready" {
			return true
		}
	}
	return false
}

// pickSlots: готовые видеокарты для поиска. Пустой список — все дискретные
// (или все, если дискретных нет).
func (e *Engine) pickSlots(want []int) []*gpuSlot {
	var ready, discrete []*gpuSlot
	for _, s := range e.slots {
		if s.state.State != "ready" {
			continue
		}
		ready = append(ready, s)
		if s.info.Discrete {
			discrete = append(discrete, s)
		}
	}
	if want == nil {
		if len(discrete) > 0 {
			return discrete
		}
		return ready
	}
	var out []*gpuSlot
	for _, s := range ready {
		for _, w := range want {
			if w == s.info.Index {
				out = append(out, s)
			}
		}
	}
	return out
}

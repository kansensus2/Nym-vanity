package main

// Видеокарта в отдельном процессе (nym-vanity.exe --gpu-worker).
// Если драйвер упадёт или зависнет, основная программа продолжит работу на CPU
// и покажет причину. Обмен — JSON-строки через stdin/stdout.

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type gpuJob struct {
	Mode       string `json:"mode"`
	Words      int    `json:"words"`
	Prefix     string `json:"prefix"`
	Suffix     string `json:"suffix"`
	Contains   string `json:"contains"`
	Passphrase string `json:"passphrase"`
	Path       string `json:"path"`
	TempLimit  int    `json:"tempLimit"`
}

type gpuReq struct {
	Op  string  `json:"op"` // run | stop
	Job *gpuJob `json:"job,omitempty"`
}

type gpuEv struct {
	Ev       string       `json:"ev"` // state | ready | error | count | found | done
	State    string       `json:"state,omitempty"`
	Name     string       `json:"name,omitempty"`
	CU       int          `json:"cu,omitempty"`
	Error    string       `json:"error,omitempty"`
	N        uint64       `json:"n,omitempty"`
	Addr     string       `json:"addr,omitempty"`
	Mnemonic string       `json:"mnemonic,omitempty"`
	Priv     string       `json:"priv,omitempty"`
	Sensor   *gpuSensor   `json:"sensor,omitempty"`
	Paused   bool         `json:"paused,omitempty"`
	Devices  []gpuDevInfo `json:"devices,omitempty"`
}

// thermalPause — видеокарта перегрелась, поиск на ней приостановлен (только в GPU-процессе).
var thermalPause atomic.Bool
var tempLimit atomic.Int64

// runGPUList — дочерний процесс: только перечисляет видеокарты.
func runGPUList() {
	initLog("gpu-list")
	enc := json.NewEncoder(os.Stdout)
	devs, err := listGPUDevices()
	if err != nil {
		logf("list: %v", err)
		enc.Encode(gpuEv{Ev: "error", Error: err.Error()})
		return
	}
	logf("list: %d device(s)", len(devs))
	enc.Encode(gpuEv{Ev: "devices", Devices: devs})
}

// ───────────────────────── дочерний процесс ─────────────────────────

func runGPUWorker() {
	initLog("gpu")
	devIndex := 0
	for i, a := range os.Args[2:] {
		if a == "--lite" {
			kernelLite = true
		}
		if a == "--device" && i+3 < len(os.Args) {
			devIndex, _ = strconv.Atoi(os.Args[i+3])
		}
	}
	logf("kernel mode: lite=%v", kernelLite)
	var outMu sync.Mutex
	enc := json.NewEncoder(os.Stdout)
	send := func(ev gpuEv) {
		outMu.Lock()
		enc.Encode(ev)
		outMu.Unlock()
	}
	defer func() {
		if r := recover(); r != nil {
			logf("panic: %v", r)
			send(gpuEv{Ev: "error", Error: fmt.Sprintf("internal error: %v", r)})
			os.Exit(3)
		}
	}()
	initTable()
	if err := selfTest(); err != nil {
		send(gpuEv{Ev: "error", Error: "cpu self-test: " + err.Error()})
		return
	}
	logf("opening GPU")
	b, err := openGPU(devIndex, func(st string) {
		logf("state %s", st)
		send(gpuEv{Ev: "state", State: st})
	})
	if err != nil {
		logf("open failed: %v", err)
		send(gpuEv{Ev: "error", Error: err.Error()})
		return
	}
	logf("device %s, %d CU; self-test", b.Name(), b.ComputeUnits())
	send(gpuEv{Ev: "state", State: "testing"})
	if err := gpuSelfTest(b); err != nil {
		logf("self-test failed: %v", err)
		send(gpuEv{Ev: "error", Error: "self-test failed: " + err.Error()})
		return
	}
	logf("ready")
	send(gpuEv{Ev: "ready", Name: b.Name(), CU: b.ComputeUnits()})

	// датчики и защита от перегрева
	info := b.Info()
	if sensor := gpuSensorFor(info.Bus, info.Name, info.Nth); sensor != nil {
		go func() {
			for {
				sv := sensor()
				lim := int(tempLimit.Load())
				if lim > 0 && sv.Temp >= lim && !thermalPause.Load() {
					logf("thermal pause: %d°C >= %d°C", sv.Temp, lim)
					thermalPause.Store(true)
				} else if thermalPause.Load() && (lim <= 0 || (sv.Temp >= 0 && sv.Temp <= lim-5)) {
					logf("thermal resume: %d°C", sv.Temp)
					thermalPause.Store(false)
				}
				send(gpuEv{Ev: "stats", Sensor: &sv, Paused: thermalPause.Load()})
				time.Sleep(2 * time.Second)
			}
		}()
	}

	var stop *atomic.Bool
	var wg sync.WaitGroup
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		var req gpuReq
		if json.Unmarshal(sc.Bytes(), &req) != nil {
			continue
		}
		switch req.Op {
		case "run":
			if req.Job == nil {
				continue
			}
			if stop != nil {
				stop.Store(true)
				wg.Wait()
			}
			stop = new(atomic.Bool)
			tempLimit.Store(int64(req.Job.TempLimit))
			wg.Add(1)
			go func(j gpuJob, stop *atomic.Bool) {
				defer wg.Done()
				logf("run %s prefix=%q suffix=%q contains=%q", j.Mode, j.Prefix, j.Suffix, j.Contains)
				if err := gpuWorkerRun(b, j, stop, send); err != nil {
					logf("run error: %v", err)
					send(gpuEv{Ev: "error", Error: err.Error()})
				}
				logf("run finished")
				send(gpuEv{Ev: "done"})
			}(*req.Job, stop)
		case "stop":
			if stop != nil {
				stop.Store(true)
			}
		}
	}
	// родитель закрыл канал — завершаемся
	if stop != nil {
		stop.Store(true)
		wg.Wait()
	}
	b.Close()
	logf("exit")
}

func gpuWorkerRun(b gpuBackend, j gpuJob, stop *atomic.Bool, send func(gpuEv)) error {
	path, err := parsePath(j.Path)
	if err != nil {
		return err
	}
	c := &config{prefix: j.Prefix, suffix: j.Suffix, contains: j.Contains, mode: j.Mode, words: j.Words}
	match := buildMatcher(c)
	var wl []string
	if j.Mode == "mnemonic" {
		if wl, err = loadWordlist(wordlistPath()); err != nil {
			return err
		}
	}
	var cnt atomic.Uint64
	found := make(chan result, 64)
	fwdDone := make(chan struct{})
	go func() {
		defer close(fwdDone)
		t := time.NewTicker(300 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case r, ok := <-found:
				if !ok {
					send(gpuEv{Ev: "count", N: cnt.Swap(0)})
					return
				}
				send(gpuEv{Ev: "found", Addr: r.addr, Mnemonic: r.mnemonic, Priv: r.priv})
			case <-t.C:
				send(gpuEv{Ev: "count", N: cnt.Swap(0)}) // также служит «пульсом»
			}
		}
	}()
	job := Job{Mode: j.Mode, Words: j.Words, Prefix: j.Prefix, Suffix: j.Suffix, Contains: j.Contains, Passphrase: j.Passphrase}
	if j.Mode == "key" {
		err = gpuKeyLoop(b, job, match, &cnt, found, stop)
	} else {
		err = gpuMnLoop(b, job, wl, path, match, &cnt, found, stop)
	}
	close(found)
	<-fwdDone
	return err
}

// ───────────────────────── родительский процесс ─────────────────────────

// tailBuf хранит начало (там причина аварии) и конец вывода stderr.
type tailBuf struct {
	mu   sync.Mutex
	head []byte
	b    []byte
}

func (t *tailBuf) Write(p []byte) (int, error) {
	t.mu.Lock()
	if n := 4096 - len(t.head); n > 0 {
		t.head = append(t.head, p[:min(n, len(p))]...)
	}
	t.b = append(t.b, p...)
	if len(t.b) > 8192 {
		t.b = t.b[len(t.b)-8192:]
	}
	t.mu.Unlock()
	return len(p), nil
}

func (t *tailBuf) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.head) + "\n...\n" + string(t.b)
}

type gpuProc struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	wmu    sync.Mutex
	stderr *tailBuf
	lastEv atomic.Int64
	dead   chan struct{}
}

func (p *gpuProc) send(r gpuReq) error {
	b, _ := json.Marshal(r)
	p.wmu.Lock()
	defer p.wmu.Unlock()
	_, err := p.stdin.Write(append(b, '\n'))
	return err
}

func (p *gpuProc) kill() {
	if p.cmd.Process != nil {
		p.cmd.Process.Kill()
	}
}

type gpuRun struct {
	label    string
	found    chan<- result
	match    func(string) bool
	job      Job
	path     []uint32
	done     chan struct{}
	once     sync.Once
	err      string
	verified atomic.Uint64
}

func (r *gpuRun) finish() { r.once.Do(func() { close(r.done) }) }

const gpuInitTimeout = 6 * time.Minute

var gpuStallTimeout = func() time.Duration {
	if v, err := strconv.Atoi(os.Getenv("NYMVANITY_STALL_SEC")); err == nil && v > 0 {
		return time.Duration(v) * time.Second
	}
	return 90 * time.Second
}()

// crashText превращает код завершения процесса в понятную причину.
func crashText(err error, stderr string) string {
	s := "GPU process stopped"
	if err != nil {
		s += " (" + err.Error() + ")"
	}
	if strings.Contains(stderr, "0xc0000005") || strings.Contains(stderr, "Exception 0x") || strings.Contains(stderr, "SIGSEGV") {
		s += ": the graphics driver crashed"
	}
	for _, l := range strings.Split(stderr, "\n") {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, "Exception 0x") || strings.HasPrefix(l, "fatal error:") || strings.HasPrefix(l, "panic:") || strings.HasPrefix(l, "SIGSEGV") || strings.HasPrefix(l, "unexpected fault") {
			s += " — " + l
			break
		}
	}
	if len(s) > 300 {
		s = s[:300]
	}
	return s + ". Log: " + logPath()
}

//go:build !windows

package main

// Не-Windows: настоящей поддержки GPU нет. Для тестов можно подключить «видеокарту»,
// исполняющую OpenCL-ядро через gcc-стенд: NYMVANITY_FAKE_GPU=<путь к harness>.
// NYMVANITY_FAKE_CRASH=init|run|hang — имитация падения/зависания драйвера.

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
)

func fakeGPUCount() int {
	if os.Getenv("NYMVANITY_FAKE_GPU") == "" {
		return 0
	}
	n := 1
	fmt.Sscan(os.Getenv("NYMVANITY_FAKE_GPUS"), &n)
	return n
}

func listGPUDevices() ([]gpuDevInfo, error) {
	n := fakeGPUCount()
	if n == 0 {
		return nil, errors.New("GPU acceleration is available in the Windows build")
	}
	var out []gpuDevInfo
	for i := 0; i < n; i++ {
		out = append(out, gpuDevInfo{Index: i, Name: fmt.Sprintf("Harness GPU %d", i+1), Vendor: "Test", CU: 1, Bus: i, Discrete: true})
	}
	return out, nil
}

func openGPU(index int, progress func(string)) (gpuBackend, error) {
	bin := os.Getenv("NYMVANITY_FAKE_GPU")
	devs, err := listGPUDevices()
	if err != nil {
		return nil, err
	}
	if index < 0 || index >= len(devs) {
		return nil, errors.New("no GPU found")
	}
	if c := os.Getenv("NYMVANITY_FAKE_CRASH_DEV"); c != "" && c == fmt.Sprint(index) {
		syscall.Kill(os.Getpid(), syscall.SIGSEGV)
	}
	progress("compiling")
	if c := os.Getenv("NYMVANITY_FAKE_CRASH"); c == "init" || (c == "init_full" && !kernelLite) {
		syscall.Kill(os.Getpid(), syscall.SIGSEGV) // как падение внутри драйвера
	}
	dir, _ := os.MkdirTemp("", "nvfake")
	return &harnessGPU{dir: dir, bin: bin, tab: gpuFullTable(), jg: gpuJG(), info: devs[index]}, nil
}

// fakeWordlist — только для тестов на Linux (NYMVANITY_FAKE_WORDLIST=1).
func fakeWordlist() []string {
	if os.Getenv("NYMVANITY_FAKE_WORDLIST") == "" {
		return nil
	}
	wl := make([]string, 2048)
	for i := range wl {
		wl[i] = fmt.Sprintf("w%04d", i)
	}
	return wl
}

func harnessU32(b []byte) []uint32 {
	out := make([]uint32, len(b)/4)
	for i := range out {
		out[i] = binary.LittleEndian.Uint32(b[4*i:])
	}
	return out
}

func (h *harnessGPU) fault() {
	h.steps++
	switch os.Getenv("NYMVANITY_FAKE_CRASH") {
	case "run":
		if h.steps == 4 { // 1–2 — самопроверка, дальше — поиск
			syscall.Kill(os.Getpid(), syscall.SIGSEGV)
		}
	case "hang":
		if h.steps == 4 {
			time.Sleep(time.Hour)
		}
	}
}

var _ = filepath.Join
var _ = fmt.Sprint
var _ = bytes.MinRead

// harnessGPU — «видеокарта», исполняющая настоящее OpenCL-ядро через gcc-стенд.
type harnessGPU struct {
	info  gpuDevInfo
	dir   string
	bin   string
	steps int
	state []uint32
	tab   []uint32
	jg    []uint32
}

func (h *harnessGPU) Name() string {
	if h.info.Name != "" {
		return h.info.Name
	}
	return "Harness GPU"
}
func (h *harnessGPU) Info() gpuDevInfo  { return h.info }
func (h *harnessGPU) ComputeUnits() int { return 1 }
func (h *harnessGPU) Close()            {}
func (h *harnessGPU) KeySetup(st []uint32) error {
	h.state = append([]uint32{}, st...)
	return nil
}

func (h *harnessGPU) exec(mode string, in []byte) ([]byte, error) {
	ip, op := filepath.Join(h.dir, "in"), filepath.Join(h.dir, "out")
	os.WriteFile(ip, in, 0o644)
	if out, err := exec.Command(h.bin, mode, ip, op).CombinedOutput(); err != nil {
		return nil, fmt.Errorf("%v %s", err, out)
	}
	return os.ReadFile(op)
}

func (h *harnessGPU) KeyStep(steps uint32, pat []uint32) (uint32, []uint32, error) {
	h.fault()
	var buf bytes.Buffer
	binary.Write(&buf, binary.LittleEndian, uint32(len(h.state)/16))
	binary.Write(&buf, binary.LittleEndian, steps)
	binary.Write(&buf, binary.LittleEndian, h.state)
	binary.Write(&buf, binary.LittleEndian, h.jg)
	binary.Write(&buf, binary.LittleEndian, pat)
	b, err := h.exec("key", buf.Bytes())
	if err != nil {
		return 0, nil, err
	}
	u := harnessU32(b)
	n := u[0]
	m := n
	if m > gpuMaxHits {
		m = gpuMaxHits
	}
	copy(h.state, u[8+gpuMaxHits*8:])
	return n, u[8 : 8+m*8], nil
}

func (h *harnessGPU) MnRun(in []uint64, n int, path []uint32, out []uint32) error {
	h.fault()
	var buf bytes.Buffer
	binary.Write(&buf, binary.LittleEndian, uint32(n))
	binary.Write(&buf, binary.LittleEndian, uint32(len(path)))
	binary.Write(&buf, binary.LittleEndian, path)
	binary.Write(&buf, binary.LittleEndian, in[:n*24])
	binary.Write(&buf, binary.LittleEndian, h.tab)
	b, err := h.exec("mn", buf.Bytes())
	if err != nil {
		return err
	}
	copy(out, harnessU32(b))
	return nil
}

// Тесты на Linux: NYMVANITY_FAKE_PAY=1 — «блокчейн», в котором оплачены все заказы.
func init() {
	if os.Getenv("NYMVANITY_FAKE_PAY") == "" {
		return
	}
	paymentsFunc = func(int) ([]chainTx, error) {
		st := newOrderStore(filepath.Join(dataDir(), "nym_vanity_orders.json"))
		var out []chainTx
		for _, o := range st.Orders {
			out = append(out, chainTx{Hash: "FAKE" + o.Code, Memo: o.Code, Time: time.Now(),
				ToUnym: new(big.Int).Mul(big.NewInt(o.PriceNYM), big.NewInt(1_000_000))})
		}
		return out, nil
	}
}

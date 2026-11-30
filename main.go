// Nym Vanity — генератор красивых адресов Nym / Nyx (n1...).
//
// Адрес Nym = Cosmos-адрес сети Nyx: BIP39 → BIP32 secp256k1, путь m/44'/118'/0'/0/0
// → RIPEMD160(SHA256(pubkey)) → bech32 с префиксом "n".
//
// Две сборки из одного кода:
//
//	nym-vanity.exe      — оконное приложение (-ldflags "-H windowsgui -X main.buildKind=gui")
//	nym-vanity-cli.exe  — консольная версия
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const version = "2.7.1"

var buildKind = "cli" // "gui" задаётся при сборке

func exeDir() string {
	if p, err := os.Executable(); err == nil {
		return filepath.Dir(p)
	}
	return "."
}

// dataDir: папка рядом с программой, если туда можно писать, иначе %APPDATA%\NymVanity.
var (
	dataDirOnce sync.Once
	dataDirVal  string
)

func dataDir() string {
	dataDirOnce.Do(func() {
		d := exeDir()
		if f, err := os.CreateTemp(d, ".nv_write_test_*"); err == nil {
			name := f.Name()
			f.Close()
			os.Remove(name)
			dataDirVal = d
			return
		}
		if cfg, err := os.UserConfigDir(); err == nil {
			p := filepath.Join(cfg, "NymVanity")
			os.MkdirAll(p, 0o700)
			dataDirVal = p
			return
		}
		dataDirVal = d
	})
	return dataDirVal
}

func resultsFilePath() string { return filepath.Join(dataDir(), "nym_vanity_found.txt") }

func wordlistPath() string {
	p := filepath.Join(exeDir(), "english.txt")
	if _, err := os.Stat(p); err == nil {
		return p
	}
	return filepath.Join(dataDir(), "english.txt")
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "--gpu-worker" {
		runGPUWorker()
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "--gpu-list" {
		runGPUList()
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "--paytest" {
		runPayTest()
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "--sysinfo" {
		runSysInfo()
		return
	}
	initLog("main")
	if buildKind == "gui" {
		runGUI()
		return
	}
	runCLI()
}

// runSysInfo — диагностика датчиков и видеокарт (nym-vanity-cli.exe --sysinfo).
func runSysInfo() {
	fmt.Println("== OpenCL GPUs ==")
	devs, err := listGPUDevices()
	if err != nil {
		fmt.Println("error:", err)
	}
	for _, d := range devs {
		fmt.Printf("#%d %s | vendor=%s cu=%d bus=%d nth=%d discrete=%v\n", d.Index, d.Name, d.Vendor, d.CU, d.Bus, d.Nth, d.Discrete)
		if f := gpuSensorFor(d.Bus, d.Name, d.Nth); f != nil {
			fmt.Printf("   sensors: %+v\n", f())
		} else {
			fmt.Println("   sensors: n/a")
		}
	}
	fmt.Println("== CPU ==")
	for i := 0; i < 4; i++ {
		l, t, src := cpuSensors()
		fmt.Printf("load=%.1f%% temp=%.1fC src=%s\n", l, t, src)
		time.Sleep(time.Second)
	}
}

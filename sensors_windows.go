//go:build windows

package main

// Датчики: температура/загрузка видеокарт NVIDIA (NVML из драйвера) и
// температура/загрузка процессора (счётчики производительности Windows, PDH).

import (
	"math"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"unsafe"
)

// ───────────────────────── NVML ─────────────────────────

type nvmlLib struct {
	ok                                         bool
	count, byIndex, pciInfo, temp, util, power uintptr
	fan, name                                  uintptr
}

var (
	nvml     nvmlLib
	nvmlOnce sync.Once
)

func nvmlLoad() *nvmlLib {
	nvmlOnce.Do(func() {
		paths := []string{
			filepath.Join(os.Getenv("SystemRoot"), "System32", "nvml.dll"),
			filepath.Join(os.Getenv("ProgramFiles"), "NVIDIA Corporation", "NVSMI", "nvml.dll"),
		}
		for _, p := range paths {
			if _, err := os.Stat(p); err != nil {
				continue
			}
			h, err := syscall.LoadLibrary(p) // полный путь — без поиска по чужим папкам
			if err != nil {
				continue
			}
			get := func(n string) uintptr {
				a, _ := syscall.GetProcAddress(h, n)
				return a
			}
			initFn := get("nvmlInit_v2")
			if initFn == 0 {
				continue
			}
			if r, _, _ := syscall.SyscallN(initFn); r != 0 {
				logf("nvmlInit failed: %d", r)
				continue
			}
			nvml.count = get("nvmlDeviceGetCount_v2")
			nvml.byIndex = get("nvmlDeviceGetHandleByIndex_v2")
			nvml.pciInfo = get("nvmlDeviceGetPciInfo_v3")
			if nvml.pciInfo == 0 {
				nvml.pciInfo = get("nvmlDeviceGetPciInfo_v2")
			}
			nvml.temp = get("nvmlDeviceGetTemperature")
			nvml.util = get("nvmlDeviceGetUtilizationRates")
			nvml.power = get("nvmlDeviceGetPowerUsage")
			nvml.fan = get("nvmlDeviceGetFanSpeed")
			nvml.name = get("nvmlDeviceGetName")
			nvml.ok = nvml.count != 0 && nvml.byIndex != 0 && nvml.temp != 0
			logf("nvml loaded from %s ok=%v", p, nvml.ok)
			break
		}
	})
	return &nvml
}

type nvmlDev struct {
	h    uintptr
	bus  int
	name string
}

func nvmlDevices() []nvmlDev {
	n := nvmlLoad()
	if !n.ok {
		return nil
	}
	var cnt uint32
	if r, _, _ := syscall.SyscallN(n.count, uintptr(unsafe.Pointer(&cnt))); r != 0 {
		return nil
	}
	var out []nvmlDev
	for i := uint32(0); i < cnt && i < 32; i++ {
		var h uintptr
		if r, _, _ := syscall.SyscallN(n.byIndex, uintptr(i), uintptr(unsafe.Pointer(&h))); r != 0 {
			continue
		}
		d := nvmlDev{h: h, bus: -1}
		if n.pciInfo != 0 {
			var pci [128]byte // nvmlPciInfo_t: busIdLegacy[16], domain, bus, ...
			if r, _, _ := syscall.SyscallN(n.pciInfo, h, uintptr(unsafe.Pointer(&pci[0]))); r == 0 {
				d.bus = int(*(*uint32)(unsafe.Pointer(&pci[20])))
			}
		}
		if n.name != 0 {
			var nb [96]byte
			if r, _, _ := syscall.SyscallN(n.name, h, uintptr(unsafe.Pointer(&nb[0])), uintptr(len(nb))); r == 0 {
				for k, c := range nb {
					if c == 0 {
						d.name = string(nb[:k])
						break
					}
				}
			}
		}
		out = append(out, d)
	}
	return out
}

// gpuSensor — показания одной видеокарты. -1 — нет данных.
type gpuSensor struct {
	Temp  int `json:"temp"`
	Util  int `json:"util"`
	Power int `json:"power"`
	Fan   int `json:"fan"`
}

func nvmlRead(h uintptr) gpuSensor {
	n := nvmlLoad()
	s := gpuSensor{-1, -1, -1, -1}
	if !n.ok || h == 0 {
		return s
	}
	var t uint32
	if r, _, _ := syscall.SyscallN(n.temp, h, 0, uintptr(unsafe.Pointer(&t))); r == 0 {
		s.Temp = int(t)
	}
	if n.util != 0 {
		var u [2]uint32
		if r, _, _ := syscall.SyscallN(n.util, h, uintptr(unsafe.Pointer(&u[0]))); r == 0 {
			s.Util = int(u[0])
		}
	}
	if n.power != 0 {
		var mw uint32
		if r, _, _ := syscall.SyscallN(n.power, h, uintptr(unsafe.Pointer(&mw))); r == 0 {
			s.Power = int(mw / 1000)
		}
	}
	if n.fan != 0 {
		var f uint32
		if r, _, _ := syscall.SyscallN(n.fan, h, uintptr(unsafe.Pointer(&f))); r == 0 {
			s.Fan = int(f)
		}
	}
	return s
}

// gpuSensorFor находит датчик видеокарты по номеру шины PCI (или по имени).
func gpuSensorFor(bus int, name string, nth int) func() gpuSensor {
	devs := nvmlDevices()
	var h uintptr
	if bus >= 0 {
		for _, d := range devs {
			if d.bus == bus {
				h = d.h
			}
		}
	}
	if h == 0 { // по имени, с учётом порядкового номера одинаковых карт
		k := 0
		for _, d := range devs {
			if d.name == name {
				if k == nth {
					h = d.h
					break
				}
				k++
			}
		}
	}
	if h == 0 {
		return nil
	}
	return func() gpuSensor { return nvmlRead(h) }
}

// ───────────────────────── PDH: процессор ─────────────────────────

type pdhMon struct {
	ok                bool
	query             uintptr
	cLoad, cTZhp, cTZ uintptr
	collect, fmtValue uintptr
	fmtArray          uintptr
}

var (
	pdh     pdhMon
	pdhOnce sync.Once
)

const pdhFmtDouble = 0x00000200

func pdhInit() *pdhMon {
	pdhOnce.Do(func() {
		dll := syscall.NewLazyDLL("pdh.dll")
		open := dll.NewProc("PdhOpenQueryW")
		add := dll.NewProc("PdhAddEnglishCounterW")
		if open.Find() != nil || add.Find() != nil {
			return
		}
		pdh.collect = dll.NewProc("PdhCollectQueryData").Addr()
		pdh.fmtValue = dll.NewProc("PdhGetFormattedCounterValue").Addr()
		pdh.fmtArray = dll.NewProc("PdhGetFormattedCounterArrayW").Addr()
		var q uintptr
		if r, _, _ := syscall.SyscallN(open.Addr(), 0, 0, uintptr(unsafe.Pointer(&q))); r != 0 {
			return
		}
		pdh.query = q
		addC := func(path string) uintptr {
			p, _ := syscall.UTF16PtrFromString(path)
			var c uintptr
			if r, _, _ := syscall.SyscallN(add.Addr(), q, uintptr(unsafe.Pointer(p)), 0, uintptr(unsafe.Pointer(&c))); r != 0 {
				return 0
			}
			return c
		}
		pdh.cLoad = addC(`\Processor(_Total)\% Processor Time`)
		pdh.cTZhp = addC(`\Thermal Zone Information(*)\High Precision Temperature`)
		pdh.cTZ = addC(`\Thermal Zone Information(*)\Temperature`)
		syscall.SyscallN(pdh.collect, q)
		pdh.ok = true
	})
	return &pdh
}

func pdhMax(c uintptr) float64 {
	if c == 0 {
		return math.NaN()
	}
	var size, count uint32
	syscall.SyscallN(pdh.fmtArray, c, pdhFmtDouble, uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&count)), 0)
	if size == 0 || size > 1<<20 {
		return math.NaN()
	}
	buf := make([]byte, size)
	if r, _, _ := syscall.SyscallN(pdh.fmtArray, c, pdhFmtDouble, uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&count)), uintptr(unsafe.Pointer(&buf[0]))); r != 0 {
		return math.NaN()
	}
	best := math.NaN()
	for i := 0; i < int(count) && (i+1)*24 <= len(buf); i++ {
		// PDH_FMT_COUNTERVALUE_ITEM_W: name ptr (8) + {CStatus uint32, pad, double}
		st := *(*uint32)(unsafe.Pointer(&buf[i*24+8]))
		v := *(*float64)(unsafe.Pointer(&buf[i*24+16]))
		if st == 0 && (math.IsNaN(best) || v > best) {
			best = v
		}
	}
	return best
}

// cpuSensors: загрузка (%), температура (°C, NaN — нет) и источник температуры.
func cpuSensors() (load, temp float64, src string) {
	p := pdhInit()
	if !p.ok {
		return math.NaN(), math.NaN(), ""
	}
	syscall.SyscallN(p.collect, p.query)
	load = math.NaN()
	if p.cLoad != 0 {
		var v [16]byte
		if r, _, _ := syscall.SyscallN(p.fmtValue, p.cLoad, pdhFmtDouble, 0, uintptr(unsafe.Pointer(&v[0]))); r == 0 {
			load = *(*float64)(unsafe.Pointer(&v[8]))
		}
	}
	temp = math.NaN()
	if hp := pdhMax(p.cTZhp); !math.IsNaN(hp) && hp > 0 {
		temp, src = hp/10-273.15, "acpi"
	} else if k := pdhMax(p.cTZ); !math.IsNaN(k) && k > 0 {
		temp, src = k-273.15, "acpi"
	}
	if temp < -20 || temp > 150 {
		temp, src = math.NaN(), ""
	}
	return
}

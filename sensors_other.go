//go:build !windows

package main

import (
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

type gpuSensor struct {
	Temp  int `json:"temp"`
	Util  int `json:"util"`
	Power int `json:"power"`
	Fan   int `json:"fan"`
}

// На Linux — только тестовые «датчики» для поддельных видеокарт.
func gpuSensorFor(bus int, name string, nth int) func() gpuSensor {
	if os.Getenv("NYMVANITY_FAKE_GPU") == "" {
		return nil
	}
	base := 58 + bus*7
	if v, err := strconv.Atoi(os.Getenv("NYMVANITY_FAKE_TEMP")); err == nil {
		base = v
	}
	return func() gpuSensor {
		return gpuSensor{Temp: base + rand.Intn(3), Util: 95 + rand.Intn(5), Power: 160 + rand.Intn(10), Fan: 55}
	}
}

var cpuPrev struct {
	sync.Mutex
	idle, total float64
}

func cpuSensors() (load, temp float64, src string) {
	load, temp = math.NaN(), math.NaN()
	if b, err := os.ReadFile("/proc/stat"); err == nil {
		f := strings.Fields(strings.SplitN(string(b), "\n", 2)[0])
		var vals []float64
		for _, x := range f[1:] {
			v, _ := strconv.ParseFloat(x, 64)
			vals = append(vals, v)
		}
		var total float64
		for _, v := range vals {
			total += v
		}
		idle := vals[3]
		cpuPrev.Lock()
		if cpuPrev.total > 0 && total > cpuPrev.total {
			load = 100 * (1 - (idle-cpuPrev.idle)/(total-cpuPrev.total))
		}
		cpuPrev.idle, cpuPrev.total = idle, total
		cpuPrev.Unlock()
	}
	zones, _ := filepath.Glob("/sys/class/thermal/thermal_zone*/temp")
	for _, z := range zones {
		if b, err := os.ReadFile(z); err == nil {
			if v, err := strconv.ParseFloat(strings.TrimSpace(string(b)), 64); err == nil && (math.IsNaN(temp) || v/1000 > temp) {
				temp, src = v/1000, "thermal"
			}
		}
	}
	return
}

func cpuTempExternal() (float64, string, bool) { return 0, "", false }

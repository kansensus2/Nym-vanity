//go:build windows

package main

// Температура процессора из MSI Afterburner (MAHMSharedMemory) или HWiNFO
// (Global\HWiNFO_SENS_SM2), если одна из этих программ запущена.
// Windows сама не отдаёт настоящую температуру CPU без драйвера.

import (
	"encoding/binary"
	"math"
	"strings"
	"syscall"
	"unsafe"
)

var (
	k32ext        = syscall.NewLazyDLL("kernel32.dll")
	procOpenMap   = k32ext.NewProc("OpenFileMappingW")
	procMapView   = k32ext.NewProc("MapViewOfFile")
	procUnmapView = k32ext.NewProc("UnmapViewOfFile")
	procVQuery    = k32ext.NewProc("VirtualQuery")
)

const fileMapRead = 0x0004

// readSharedMem копирует общую память с указанным именем (не больше max байт).
func readSharedMem(name string, max int) []byte {
	n, _ := syscall.UTF16PtrFromString(name)
	h, _, _ := procOpenMap.Call(fileMapRead, 0, uintptr(unsafe.Pointer(n)))
	if h == 0 {
		return nil
	}
	defer syscall.CloseHandle(syscall.Handle(h))
	addr, _, _ := procMapView.Call(h, fileMapRead, 0, 0, 0)
	if addr == 0 {
		return nil
	}
	defer procUnmapView.Call(addr)
	var mbi [48]byte // MEMORY_BASIC_INFORMATION (x64): RegionSize — по смещению 24
	if r, _, _ := procVQuery.Call(addr, uintptr(unsafe.Pointer(&mbi[0])), uintptr(len(mbi))); r == 0 {
		return nil
	}
	size := int(binary.LittleEndian.Uint64(mbi[24:]))
	if size <= 0 {
		return nil
	}
	if size > max {
		size = max
	}
	out := make([]byte, size)
	// адрес отображённой памяти вне кучи Go
	ptr := *(*unsafe.Pointer)(unsafe.Pointer(&addr))
	copy(out, unsafe.Slice((*byte)(ptr), size))
	return out
}

func hasSig(b []byte, a, c uint32) bool {
	v := binary.LittleEndian.Uint32(b)
	return v == a || v == c
}

func cstr(b []byte) string {
	for i, c := range b {
		if c == 0 {
			return string(b[:i])
		}
	}
	return string(b)
}

// MSI Afterburner: заголовок 'MAHM', записи по 260×5 байт имён + float data.
func afterburnerCPUTemp() (float64, bool) {
	b := readSharedMem("MAHMSharedMemory", 4<<20)
	if len(b) < 32 || !hasSig(b, 0x4D41484D, 0x4D48414D) {
		return 0, false
	}
	hdr := int(binary.LittleEndian.Uint32(b[8:]))
	num := int(binary.LittleEndian.Uint32(b[12:]))
	esz := int(binary.LittleEndian.Uint32(b[16:]))
	best := math.NaN()
	for i := 0; i < num && i < 1024; i++ {
		o := hdr + i*esz
		if o+1304 > len(b) || esz < 1304 {
			break
		}
		name := strings.ToLower(cstr(b[o : o+260]))
		if !strings.HasPrefix(name, "cpu") || !strings.Contains(name, "temperature") {
			continue
		}
		v := float64(math.Float32frombits(binary.LittleEndian.Uint32(b[o+1300:])))
		if v > 0 && v < 150 && (math.IsNaN(best) || v > best) {
			best = v
		}
	}
	return best, !math.IsNaN(best)
}

// HWiNFO: заголовок 'HWiS', записи показаний с меткой и значением double.
func hwinfoCPUTemp() (float64, bool) {
	b := readSharedMem(`Global\HWiNFO_SENS_SM2`, 8<<20)
	if len(b) < 44 || !hasSig(b, 0x53695748, 0x48576953) { // 'HWiS'
		return 0, false
	}
	offR := int(binary.LittleEndian.Uint32(b[32:]))
	szR := int(binary.LittleEndian.Uint32(b[36:]))
	numR := int(binary.LittleEndian.Uint32(b[40:]))
	prefer := []string{"cpu (tctl/tdie)", "cpu package", "cpu die (average)", "core max", "cpu"}
	vals := map[string]float64{}
	for i := 0; i < numR && i < 4096; i++ {
		o := offR + i*szR
		if o+316 > len(b) || szR < 316 {
			break
		}
		if binary.LittleEndian.Uint32(b[o:]) != 1 { // 1 = температура
			continue
		}
		label := strings.ToLower(cstr(b[o+12 : o+140]))
		v := math.Float64frombits(binary.LittleEndian.Uint64(b[o+284:])) // упакованная структура: Value после 12+128+128+16
		if v > 0 && v < 150 {
			if _, ok := vals[label]; !ok {
				vals[label] = v
			}
		}
	}
	for _, p := range prefer {
		if v, ok := vals[p]; ok {
			return v, true
		}
	}
	return 0, false
}

func cpuTempExternal() (float64, string, bool) {
	if v, ok := afterburnerCPUTemp(); ok {
		return v, "afterburner", true
	}
	if v, ok := hwinfoCPUTemp(); ok {
		return v, "hwinfo", true
	}
	return 0, "", false
}

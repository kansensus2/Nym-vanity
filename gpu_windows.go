//go:build windows

package main

// OpenCL через OpenCL.dll (ставится вместе с драйвером NVIDIA/AMD/Intel).
// Вызовы через syscall — без cgo и без внешних библиотек.

import (
	"errors"
	"fmt"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"unsafe"
)

const (
	clSuccess            = 0
	clDeviceTypeGPU      = 1 << 2
	clDeviceName         = 0x102B
	clDeviceVendor       = 0x102C
	clDeviceComputeUnits = 0x1002
	clPlatformName       = 0x0902
	clProgramBuildLog    = 0x1183
	clMemReadWrite       = 1 << 0
	clMemReadOnly        = 1 << 2
	clTrue               = 1
)

type clProcs struct {
	getPlatformIDs, getPlatformInfo, getDeviceIDs, getDeviceInfo        uintptr
	createContext, createCommandQueue, createProgramWithSource          uintptr
	buildProgram, getProgramBuildInfo, createKernel, createBuffer       uintptr
	setKernelArg, enqueueWriteBuffer, enqueueReadBuffer, enqueueNDRange uintptr
	finish, releaseMem, releaseKernel, releaseProgram, releaseQueue     uintptr
	releaseContext                                                      uintptr
}

func loadOpenCL() (*clProcs, error) {
	k32 := syscall.NewLazyDLL("kernel32.dll")
	loadEx := k32.NewProc("LoadLibraryExW")
	name, _ := syscall.UTF16PtrFromString("OpenCL.dll")
	const loadLibrarySearchSystem32 = 0x00000800
	h, _, e := loadEx.Call(uintptr(unsafe.Pointer(name)), 0, loadLibrarySearchSystem32)
	if h == 0 {
		return nil, fmt.Errorf("OpenCL.dll not found (%v) — install the latest GPU driver", e)
	}
	p := &clProcs{}
	get := func(n string) uintptr {
		a, err := syscall.GetProcAddress(syscall.Handle(h), n)
		if err != nil {
			return 0
		}
		return a
	}
	p.getPlatformIDs = get("clGetPlatformIDs")
	p.getPlatformInfo = get("clGetPlatformInfo")
	p.getDeviceIDs = get("clGetDeviceIDs")
	p.getDeviceInfo = get("clGetDeviceInfo")
	p.createContext = get("clCreateContext")
	p.createCommandQueue = get("clCreateCommandQueue")
	p.createProgramWithSource = get("clCreateProgramWithSource")
	p.buildProgram = get("clBuildProgram")
	p.getProgramBuildInfo = get("clGetProgramBuildInfo")
	p.createKernel = get("clCreateKernel")
	p.createBuffer = get("clCreateBuffer")
	p.setKernelArg = get("clSetKernelArg")
	p.enqueueWriteBuffer = get("clEnqueueWriteBuffer")
	p.enqueueReadBuffer = get("clEnqueueReadBuffer")
	p.enqueueNDRange = get("clEnqueueNDRangeKernel")
	p.finish = get("clFinish")
	p.releaseMem = get("clReleaseMemObject")
	p.releaseKernel = get("clReleaseKernel")
	p.releaseProgram = get("clReleaseProgram")
	p.releaseQueue = get("clReleaseCommandQueue")
	p.releaseContext = get("clReleaseContext")
	for _, a := range []uintptr{p.getPlatformIDs, p.getDeviceIDs, p.createContext, p.createCommandQueue,
		p.createProgramWithSource, p.buildProgram, p.createKernel, p.createBuffer, p.setKernelArg,
		p.enqueueWriteBuffer, p.enqueueReadBuffer, p.enqueueNDRange, p.finish} {
		if a == 0 {
			return nil, errors.New("OpenCL.dll: missing functions")
		}
	}
	return p, nil
}

// st/sp принимают результат syscall.SyscallN напрямую: указатели передаются
// прямо в SyscallN (правило unsafe №4), поэтому Go не переместит их во время вызова.
func st(r, _ uintptr, _ syscall.Errno) int32   { return int32(r) }
func sp(r, _ uintptr, _ syscall.Errno) uintptr { return r }

type clGPU struct {
	p               *clProcs
	dev, ctx, queue uintptr
	prog, kKey, kMn uintptr
	name            string
	cu              int
	bufJG, bufTab   uintptr
	bufPath, bufPat uintptr
	bufHits         uintptr
	bufState        uintptr
	stateSize       int
	bufIn, bufOut   uintptr
	inCap           int
	hitsHost        []uint32
	info            gpuDevInfo
}

func (g *clGPU) devInfoStr(dev uintptr, param uint32) string {
	buf := make([]byte, 512)
	var sz uintptr
	if st(syscall.SyscallN(g.p.getDeviceInfo, dev, uintptr(param), uintptr(len(buf)), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&sz)))) != clSuccess {
		return ""
	}
	return strings.TrimRight(string(buf[:sz]), "\x00 ")
}

func (g *clGPU) devInfoU32(dev uintptr, param uint32) uint32 {
	var v uint32
	st(syscall.SyscallN(g.p.getDeviceInfo, dev, uintptr(param), 4, uintptr(unsafe.Pointer(&v)), 0))
	return v
}

const clDevicePCIBusIDNV = 0x4008

// clEnumerate: все видеокарты всех платформ OpenCL, дискретные NVIDIA/AMD — первыми.
func clEnumerate(p *clProcs) ([]gpuDevInfo, []uintptr) {
	g := &clGPU{p: p}
	var nplat uint32
	if st(syscall.SyscallN(p.getPlatformIDs, 0, 0, uintptr(unsafe.Pointer(&nplat)))) != clSuccess || nplat == 0 {
		return nil, nil
	}
	plats := make([]uintptr, nplat)
	st(syscall.SyscallN(p.getPlatformIDs, uintptr(nplat), uintptr(unsafe.Pointer(&plats[0])), 0))
	type cand struct {
		info  gpuDevInfo
		dev   uintptr
		score int
	}
	var cands []cand
	for _, pl := range plats {
		var nd uint32
		if st(syscall.SyscallN(p.getDeviceIDs, pl, clDeviceTypeGPU, 0, 0, uintptr(unsafe.Pointer(&nd)))) != clSuccess || nd == 0 {
			continue
		}
		devs := make([]uintptr, nd)
		st(syscall.SyscallN(p.getDeviceIDs, pl, clDeviceTypeGPU, uintptr(nd), uintptr(unsafe.Pointer(&devs[0])), 0))
		for _, d := range devs {
			name := g.devInfoStr(d, clDeviceName)
			vendor := g.devInfoStr(d, clDeviceVendor)
			lv := strings.ToLower(vendor)
			cu := int(g.devInfoU32(d, clDeviceComputeUnits))
			info := gpuDevInfo{Name: name, Vendor: vendor, CU: cu, Bus: -1}
			score := cu
			switch {
			case strings.Contains(lv, "nvidia"):
				info.Discrete = true
				var bus uint32
				if st(syscall.SyscallN(p.getDeviceInfo, d, clDevicePCIBusIDNV, 4, uintptr(unsafe.Pointer(&bus)), 0)) == clSuccess {
					info.Bus = int(bus)
				}
				score += 10000
			case strings.Contains(lv, "amd") || strings.Contains(lv, "advanced micro"):
				info.Discrete = true
				score += 10000
			}
			cands = append(cands, cand{info, d, score})
		}
	}
	sort.SliceStable(cands, func(i, j int) bool { return cands[i].score > cands[j].score })
	infos := make([]gpuDevInfo, len(cands))
	ids := make([]uintptr, len(cands))
	seen := map[string]int{}
	for i, c := range cands {
		c.info.Index = i
		c.info.Nth = seen[c.info.Name]
		seen[c.info.Name]++
		infos[i], ids[i] = c.info, c.dev
	}
	return infos, ids
}

func listGPUDevices() ([]gpuDevInfo, error) {
	p, err := loadOpenCL()
	if err != nil {
		return nil, err
	}
	infos, _ := clEnumerate(p)
	if len(infos) == 0 {
		return nil, errors.New("no GPU found")
	}
	return infos, nil
}

func openGPU(index int, progress func(string)) (gpuBackend, error) {
	p, err := loadOpenCL()
	if err != nil {
		return nil, err
	}
	g := &clGPU{p: p}
	infos, ids := clEnumerate(p)
	if index < 0 || index >= len(infos) {
		return nil, errors.New("no GPU found")
	}
	g.info = infos[index]
	g.dev, g.name, g.cu = ids[index], infos[index].Name, infos[index].CU
	if g.cu < 1 {
		g.cu = 8
	}

	var errc int32
	g.ctx = sp(syscall.SyscallN(p.createContext, 0, 1, uintptr(unsafe.Pointer(&g.dev)), 0, 0, uintptr(unsafe.Pointer(&errc))))
	if errc != clSuccess || g.ctx == 0 {
		return nil, fmt.Errorf("clCreateContext: %d", errc)
	}
	g.queue = sp(syscall.SyscallN(p.createCommandQueue, g.ctx, g.dev, 0, uintptr(unsafe.Pointer(&errc))))
	if errc != clSuccess {
		return nil, fmt.Errorf("clCreateCommandQueue: %d", errc)
	}

	progress("compiling")
	src := []byte(kernelSource())
	srcPtr := uintptr(unsafe.Pointer(&src[0]))
	srcLen := uintptr(len(src))
	g.prog = sp(syscall.SyscallN(p.createProgramWithSource, g.ctx, 1, uintptr(unsafe.Pointer(&srcPtr)), uintptr(unsafe.Pointer(&srcLen)), uintptr(unsafe.Pointer(&errc))))
	runtime.KeepAlive(src)
	if errc != clSuccess {
		return nil, fmt.Errorf("clCreateProgramWithSource: %d", errc)
	}
	opts := append([]byte(kernelBuildOptions()), 0)
	if r := st(syscall.SyscallN(p.buildProgram, g.prog, 1, uintptr(unsafe.Pointer(&g.dev)), uintptr(unsafe.Pointer(&opts[0])), 0, 0)); r != clSuccess {
		log := make([]byte, 16384)
		var sz uintptr
		st(syscall.SyscallN(p.getProgramBuildInfo, g.prog, g.dev, clProgramBuildLog, uintptr(len(log)), uintptr(unsafe.Pointer(&log[0])), uintptr(unsafe.Pointer(&sz))))
		if sz > uintptr(len(log)) {
			sz = uintptr(len(log))
		}
		l := strings.TrimSpace(string(log[:sz]))
		if len(l) > 600 {
			l = l[:600]
		}
		return nil, fmt.Errorf("kernel build failed (%d): %s", r, l)
	}
	runtime.KeepAlive(opts)
	mk := func(name string) (uintptr, error) {
		n := append([]byte(name), 0)
		k := sp(syscall.SyscallN(p.createKernel, g.prog, uintptr(unsafe.Pointer(&n[0])), uintptr(unsafe.Pointer(&errc))))
		if errc != clSuccess {
			return 0, fmt.Errorf("clCreateKernel %s: %d", name, errc)
		}
		return k, nil
	}
	if g.kKey, err = mk("key_walk"); err != nil {
		return nil, err
	}
	if g.kMn, err = mk("mnemonic_derive"); err != nil {
		return nil, err
	}

	// постоянные буферы
	jg := gpuJG()
	if g.bufJG, err = g.newBuf(clMemReadOnly, len(jg)*4); err != nil {
		return nil, err
	}
	if err = g.write(g.bufJG, unsafe.Pointer(&jg[0]), len(jg)*4); err != nil {
		return nil, err
	}
	tab := gpuFullTable()
	if g.bufTab, err = g.newBuf(clMemReadOnly, len(tab)*4); err != nil {
		return nil, err
	}
	if err = g.write(g.bufTab, unsafe.Pointer(&tab[0]), len(tab)*4); err != nil {
		return nil, err
	}
	if g.bufPat, err = g.newBuf(clMemReadOnly, gpuPatLen*4); err != nil {
		return nil, err
	}
	if g.bufPath, err = g.newBuf(clMemReadOnly, 16*4); err != nil {
		return nil, err
	}
	g.hitsHost = make([]uint32, 8+gpuMaxHits*8)
	if g.bufHits, err = g.newBuf(clMemReadWrite, len(g.hitsHost)*4); err != nil {
		return nil, err
	}
	return g, nil
}

func (g *clGPU) newBuf(flags uint64, size int) (uintptr, error) {
	var errc int32
	b := sp(syscall.SyscallN(g.p.createBuffer, g.ctx, uintptr(flags), uintptr(size), 0, uintptr(unsafe.Pointer(&errc))))
	if errc != clSuccess {
		return 0, fmt.Errorf("clCreateBuffer(%d bytes): %d", size, errc)
	}
	return b, nil
}

func (g *clGPU) write(buf uintptr, ptr unsafe.Pointer, size int) error {
	if r := st(syscall.SyscallN(g.p.enqueueWriteBuffer, g.queue, buf, clTrue, 0, uintptr(size), uintptr(ptr), 0, 0, 0)); r != clSuccess {
		return fmt.Errorf("clEnqueueWriteBuffer: %d", r)
	}
	return nil
}

func (g *clGPU) read(buf uintptr, ptr unsafe.Pointer, size int) error {
	if r := st(syscall.SyscallN(g.p.enqueueReadBuffer, g.queue, buf, clTrue, 0, uintptr(size), uintptr(ptr), 0, 0, 0)); r != clSuccess {
		return fmt.Errorf("clEnqueueReadBuffer: %d", r)
	}
	return nil
}

func (g *clGPU) argMem(k uintptr, i int, m uintptr) error {
	if r := st(syscall.SyscallN(g.p.setKernelArg, k, uintptr(i), 8, uintptr(unsafe.Pointer(&m)))); r != clSuccess {
		return fmt.Errorf("clSetKernelArg %d: %d", i, r)
	}
	return nil
}

func (g *clGPU) argU32(k uintptr, i int, v uint32) error {
	if r := st(syscall.SyscallN(g.p.setKernelArg, k, uintptr(i), 4, uintptr(unsafe.Pointer(&v)))); r != clSuccess {
		return fmt.Errorf("clSetKernelArg %d: %d", i, r)
	}
	return nil
}

func (g *clGPU) run(k uintptr, global int) error {
	gs := uintptr(global)
	var ls uintptr = 64
	if r := st(syscall.SyscallN(g.p.enqueueNDRange, g.queue, k, 1, 0, uintptr(unsafe.Pointer(&gs)), uintptr(unsafe.Pointer(&ls)), 0, 0, 0)); r != clSuccess {
		return fmt.Errorf("clEnqueueNDRangeKernel: %d", r)
	}
	if r := st(syscall.SyscallN(g.p.finish, g.queue)); r != clSuccess {
		return fmt.Errorf("clFinish: %d (driver may have reset the GPU)", r)
	}
	return nil
}

func (g *clGPU) Name() string      { return g.name }
func (g *clGPU) Info() gpuDevInfo  { return g.info }
func (g *clGPU) ComputeUnits() int { return g.cu }

func (g *clGPU) KeySetup(state []uint32) error {
	size := len(state) * 4
	if g.bufState == 0 || g.stateSize != size {
		if g.bufState != 0 {
			st(syscall.SyscallN(g.p.releaseMem, g.bufState))
		}
		b, err := g.newBuf(clMemReadWrite, size)
		if err != nil {
			return err
		}
		g.bufState, g.stateSize = b, size
	}
	return g.write(g.bufState, unsafe.Pointer(&state[0]), size)
}

func (g *clGPU) KeyStep(steps uint32, pat []uint32) (uint32, []uint32, error) {
	threads := g.stateSize / 64
	var zero uint32
	if err := g.write(g.bufHits, unsafe.Pointer(&zero), 4); err != nil {
		return 0, nil, err
	}
	if err := g.write(g.bufPat, unsafe.Pointer(&pat[0]), gpuPatLen*4); err != nil {
		return 0, nil, err
	}
	k := g.kKey
	for _, e := range []error{g.argMem(k, 0, g.bufState), g.argMem(k, 1, g.bufJG), g.argU32(k, 2, steps),
		g.argMem(k, 3, g.bufPat), g.argMem(k, 4, g.bufHits), g.argU32(k, 5, gpuMaxHits)} {
		if e != nil {
			return 0, nil, e
		}
	}
	if err := g.run(k, threads); err != nil {
		return 0, nil, err
	}
	if err := g.read(g.bufHits, unsafe.Pointer(&g.hitsHost[0]), 4); err != nil {
		return 0, nil, err
	}
	n := g.hitsHost[0]
	m := n
	if m > gpuMaxHits {
		m = gpuMaxHits
	}
	if m > 0 {
		if err := g.read(g.bufHits, unsafe.Pointer(&g.hitsHost[0]), int(8+m*8)*4); err != nil {
			return 0, nil, err
		}
	}
	return n, g.hitsHost[8 : 8+m*8], nil
}

func (g *clGPU) MnRun(in []uint64, n int, path []uint32, out []uint32) error {
	global := (n + 63) / 64 * 64
	if g.inCap < global {
		if g.bufIn != 0 {
			st(syscall.SyscallN(g.p.releaseMem, g.bufIn))
			st(syscall.SyscallN(g.p.releaseMem, g.bufOut))
		}
		var err error
		if g.bufIn, err = g.newBuf(clMemReadOnly, global*24*8); err != nil {
			return err
		}
		if g.bufOut, err = g.newBuf(clMemReadWrite, global*5*4); err != nil {
			return err
		}
		g.inCap = global
	}
	if err := g.write(g.bufIn, unsafe.Pointer(&in[0]), n*24*8); err != nil {
		return err
	}
	var pbuf [16]uint32
	copy(pbuf[:], path)
	if err := g.write(g.bufPath, unsafe.Pointer(&pbuf[0]), 16*4); err != nil {
		return err
	}
	k := g.kMn
	for _, e := range []error{g.argMem(k, 0, g.bufIn), g.argMem(k, 1, g.bufTab), g.argMem(k, 2, g.bufPath),
		g.argU32(k, 3, uint32(len(path))), g.argMem(k, 4, g.bufOut), g.argU32(k, 5, uint32(n))} {
		if e != nil {
			return e
		}
	}
	if err := g.run(k, global); err != nil {
		return err
	}
	return g.read(g.bufOut, unsafe.Pointer(&out[0]), n*5*4)
}

func (g *clGPU) Close() {
	for _, b := range []uintptr{g.bufJG, g.bufTab, g.bufPath, g.bufPat, g.bufHits, g.bufState, g.bufIn, g.bufOut} {
		if b != 0 && g.p.releaseMem != 0 {
			st(syscall.SyscallN(g.p.releaseMem, b))
		}
	}
	if g.kKey != 0 {
		st(syscall.SyscallN(g.p.releaseKernel, g.kKey))
	}
	if g.kMn != 0 {
		st(syscall.SyscallN(g.p.releaseKernel, g.kMn))
	}
	if g.prog != 0 {
		st(syscall.SyscallN(g.p.releaseProgram, g.prog))
	}
	if g.queue != 0 {
		st(syscall.SyscallN(g.p.releaseQueue, g.queue))
	}
	if g.ctx != 0 {
		st(syscall.SyscallN(g.p.releaseContext, g.ctx))
	}
}

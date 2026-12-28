package network

import (
	"context"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"agentum/internal/mesh"
	"golang.org/x/sys/windows"
)

var kernel = windows.NewLazySystemDLL("kernel32.dll")
var memoryStatus = kernel.NewProc("GlobalMemoryStatusEx")
var times = kernel.NewProc("GetSystemTimes")
var lastIdle, lastTotal uint64

func init() {
	measure = windowsResources
	prepareCLI = func(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true} }
}
func windowsResources(ctx context.Context, r *mesh.Resources) {
	var mem struct {
		Length, Load                                                     uint32
		Total, Available, Page, FreePage, Virtual, FreeVirtual, Extended uint64
	}
	mem.Length = uint32(unsafe.Sizeof(mem))
	if ok, _, _ := memoryStatus.Call(uintptr(unsafe.Pointer(&mem))); ok != 0 {
		r.RAM = int(mem.Total >> 20)
		r.Free = int(mem.Available >> 20)
	}
	var idle, k, u uint64
	if ok, _, _ := times.Call(uintptr(unsafe.Pointer(&idle)), uintptr(unsafe.Pointer(&k)), uintptr(unsafe.Pointer(&u))); ok != 0 {
		total := k + u
		if lastTotal != 0 && total > lastTotal && idle >= lastIdle {
			load := 100 - min(100, int(100*(idle-lastIdle)/(total-lastTotal)))
			r.Load = &load
		}
		lastTotal, lastIdle = total, idle
	}
	dir, err := windows.GetSystemDirectory()
	if err != nil {
		return
	}
	path, _ := windows.UTF16PtrFromString(dir)
	var avail uint64
	if windows.GetDiskFreeSpaceEx(path, &avail, nil, nil) == nil {
		r.Disk = int64(avail >> 20)
	}
	// Optional vendor metrics. Never look up executables in the project or PATH.
	child, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(child, filepath.Join(dir, "nvidia-smi.exe"), "--query-gpu=name,memory.total,memory.free,utilization.gpu,temperature.gpu,power.draw", "--format=csv,noheader,nounits")
	cmd.Dir = dir
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	buf, err := cmd.Output()
	if err != nil {
		return
	}
	fields := strings.Split(strings.SplitN(string(buf), "\n", 2)[0], ",")
	if len(fields) != 6 {
		return
	}
	number := func(i int) *int {
		x, err := strconv.ParseFloat(strings.TrimSpace(fields[i]), 64)
		if err != nil {
			return nil
		}
		n := int(x)
		return &n
	}
	r.GPU = strings.TrimSpace(fields[0])
	if n := number(1); n != nil {
		r.VRAM = *n
	}
	if n := number(2); n != nil {
		r.VRAMFree = *n
	}
	r.Util, r.Temp, r.Watts = number(3), number(4), number(5)
}

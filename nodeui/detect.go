package nodeui

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

type hardware struct {
	OS, CPU             string
	Cores, RAM, Workers int // logical CPUs, physical memory MiB, heuristic only
	GPUs                []gpu
	Engines             []endpoint
}
type gpu struct {
	Name, Memory string
	FreeMiB      int
}
type endpoint struct {
	URL       string
	Models    []string
	Automatic []string
	Available bool
}

func number(v string) int { n, _ := strconv.Atoi(strings.TrimSpace(v)); return max(n, 0) }
func value(data string, keys ...string) string {
	for _, k := range keys {
		for line := range strings.SplitSeq(data, "\n") {
			key, v, ok := strings.Cut(line, ":")
			if ok && strings.TrimSpace(key) == k {
				return strings.TrimSpace(v)
			}
		}
	}
	return ""
}
func read(file string) string {
	f, e := os.Open(file)
	if e != nil {
		return ""
	}
	defer f.Close()
	b, _ := io.ReadAll(io.LimitReader(f, 128<<10))
	return strings.TrimSpace(string(b))
}
func run(ctx context.Context, path string, args ...string) string {
	// Fixed executable paths and arguments only. Discard diagnostics.
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.WaitDelay = 300 * time.Millisecond
	var b bytes.Buffer
	cmd.Stdout = &b
	if cmd.Run() != nil {
		return ""
	}
	return strings.TrimSpace(b.String())
}
func macGPUs(data string, unified bool) []gpu {
	var info struct {
		Displays []map[string]any `json:"SPDisplaysDataType"`
	}
	if json.Unmarshal([]byte(data), &info) != nil {
		return nil
	}
	var result []gpu
	for _, d := range info.Displays {
		get := func(keys ...string) string {
			for _, k := range keys {
				if s, ok := d[k].(string); ok && s != "" {
					return s
				}
			}
			return ""
		}
		name := get("sppci_model", "_name")
		memory := get("spdisplays_vram", "spdisplays_vram_shared")
		if unified && strings.HasPrefix(name, "Apple") {
			memory = "Unified memory"
		}
		if name != "" {
			result = append(result, gpu{Name: name, Memory: memory})
		}
	}
	return result
}
func mem(mib int) string {
	if mib <= 0 {
		return ""
	}
	return strconv.FormatFloat(float64(mib)/1024, 'f', 1, 64) + " GiB VRAM"
}
func nvidia(data string) []gpu {
	var out []gpu
	for row := range strings.SplitSeq(data, "\n") {
		p := strings.Split(row, ",")
		if len(p) != 3 || !text(strings.TrimSpace(p[0]), 200) {
			continue
		}
		out = append(out, gpu{Name: strings.TrimSpace(p[0]), Memory: mem(number(p[1])), FreeMiB: min(number(p[1]), number(p[2]))})
	}
	return out
}
func linuxGPUs(ctx context.Context) []gpu {
	out := nvidia(run(ctx, "/usr/bin/nvidia-smi", "--query-gpu=name,memory.total,memory.free", "--format=csv,noheader,nounits"))
	hasNV := len(out) > 0
	cards, _ := filepath.Glob("/sys/class/drm/card[0-9]*/device")
	for _, d := range cards {
		id := read(d + "/vendor")
		if id == "" || id == "0x10de" && hasNV {
			continue
		}
		vendor := map[string]string{"0x1002": "AMD", "0x8086": "Intel", "0x10de": "NVIDIA"}[id]
		if vendor == "" {
			vendor = id
		}
		name := read(d + "/product_name")
		if name == "" {
			name = vendor + " · PCI " + read(d+"/device")
		}
		total := number(read(d+"/mem_info_vram_total")) >> 20
		free := 0
		if used := read(d + "/mem_info_vram_used"); used != "" {
			free = max(0, total-(number(used)>>20))
		}
		out = append(out, gpu{Name: name, Memory: mem(total), FreeMiB: free})
	}
	return out
}
func (h hardware) suggested() int {
	// Never pool distinct cards or count host memory as dedicated VRAM.
	// This estimates a cautious starting point, not supported context length.
	best := 0
	for _, g := range h.GPUs {
		best = max(best, g.FreeMiB)
	}
	if best >= 48*1024 && h.RAM >= 32*1024 && h.Cores >= 8 {
		return 2
	}
	return 1
}
func models(ctx context.Context, base string) endpoint {
	tr := localTransport()
	out := requestModels(ctx, base, tr)
	if len(out.Models) > 0 {
		tags := installedTags(ctx, base, tr)
		for _, model := range out.Models {
			if tags[model] != "" {
				out.Automatic = append(out.Automatic, model)
			}
		}
	}
	return out
}
func requestModels(ctx context.Context, base string, tr http.RoundTripper) endpoint {
	out := endpoint{URL: base}
	data := inventory(ctx, base, "/v1/models", tr)
	var list struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if json.Unmarshal(data, &list) != nil || list.Data == nil {
		return out
	}
	out.Available = true
	for _, m := range list.Data {
		if localModel(m.ID) && !slices.Contains(out.Models, m.ID) {
			out.Models = append(out.Models, m.ID)
			if len(out.Models) == 128 {
				break
			}
		}
	}
	return out
}
func discover(parent context.Context, custom string) hardware {
	ctx, cancel := context.WithTimeout(parent, 6*time.Second)
	defer cancel()
	targets := []string{"http://127.0.0.1:11434/v1", "http://127.0.0.1:8000/v1"}
	if custom != "" && !slices.Contains(targets, custom) {
		targets = append(targets, custom)
	}
	h := hardware{OS: runtime.GOOS + " / " + runtime.GOARCH, Cores: runtime.NumCPU(), Engines: make([]endpoint, len(targets))}
	var wg sync.WaitGroup
	for i, base := range targets {
		wg.Go(func() { h.Engines[i] = models(ctx, base) })
	}
	switch runtime.GOOS {
	case "darwin":
		h.CPU = run(ctx, "/usr/sbin/sysctl", "-n", "machdep.cpu.brand_string")
		h.RAM = number(run(ctx, "/usr/sbin/sysctl", "-n", "hw.memsize")) >> 20
		h.GPUs = macGPUs(run(ctx, "/usr/sbin/system_profiler", "SPDisplaysDataType", "-json"), runtime.GOARCH == "arm64")
	case "linux":
		h.CPU = value(read("/proc/cpuinfo"), "model name", "Hardware", "Processor")
		h.RAM = number(strings.TrimSuffix(value(read("/proc/meminfo"), "MemTotal"), "kB")) >> 10
		h.GPUs = linuxGPUs(ctx)
	}
	wg.Wait()
	h.Workers = h.suggested()
	return h
}

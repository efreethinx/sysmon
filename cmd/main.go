package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"sysmon/internal/collector"
	"sysmon/internal/services"
	"sysmon/web"

	ui "github.com/gizak/termui/v3"
	"github.com/gizak/termui/v3/widgets"
)

func main() {
	mode := flag.String("mode", "tui", "mode jalankan: tui atau web")
	addr := flag.String("addr", "127.0.0.1:8080", "alamat listen untuk mode web")
	flag.Parse()

	col := collector.New()

	switch *mode {
	case "web":
		runWeb(col, *addr)
	case "tui":
		runTUI(col)
	default:
		log.Fatalf("mode tidak dikenal: %s (gunakan tui atau web)", *mode)
	}
}

func runWeb(col *collector.Collector, addr string) {
	mux := http.NewServeMux()

	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		data, err := web.FS.ReadFile("index.html")
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(data)
	})

	mux.HandleFunc("/api/metrics", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(col.Collect())
	})

	mux.HandleFunc("/api/services", func(w http.ResponseWriter, r *http.Request) {
		units, err := services.ListSystemd()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(units)
	})

	mux.HandleFunc("/api/services/action", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			Name   string `json:"name"`
			Action string `json:"action"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "payload tidak valid", http.StatusBadRequest)
			return
		}
		if err := services.Action(req.Name, req.Action); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	})
	
	log.Printf("Web monitor aktif di http://%s", addr)
	log.Fatal(http.ListenAndServe(addr, mux))
}

func runTUI(col *collector.Collector) {
	if err := ui.Init(); err != nil {
		log.Fatalf("Gagal inisialisasi UI terminal: %v", err)
	}
	defer ui.Close()

	diskPie := widgets.NewPieChart()
	diskPie.Title = " Disk Root (/) "

	infoBox := widgets.NewParagraph()
	infoBox.Title = " Hardware & Topologi "

	netBox := widgets.NewParagraph()
	netBox.Title = " Jaringan & Proses "

	formatAccel := func(label string, d collector.DeviceMetric) string {
		if !d.Available {
			return fmt.Sprintf("%s: N/A", label)
		}
		if d.UtilPct != nil {
			if d.MemPct != nil {
				return fmt.Sprintf("%s: %s (%.1f%%, VRAM %.1f%%)", label, d.Name, *d.UtilPct, *d.MemPct)
			}
			return fmt.Sprintf("%s: %s (%.1f%%)", label, d.Name, *d.UtilPct)
		}
		return fmt.Sprintf("%s: %s (aktif)", label, d.Name)
	}

	layout := func(w, h int) {
		if w < 60 {
			w = 60
		}
		if h < 24 {
			h = 24
		}

		topH := h * 58 / 100
		if topH < 14 {
			topH = 14
		}
		if topH > h-8 {
			topH = h - 8
		}

		pieW := w * 44 / 100
		if pieW < 28 {
			pieW = 28
		}
		if pieW > w-24 {
			pieW = w / 2
		}

		diskPie.SetRect(0, 0, pieW, topH)
		infoBox.SetRect(pieW, 0, w, topH)
		netBox.SetRect(0, topH, w, h)
	}

	render := func() {
		w, h := ui.TerminalDimensions()
		layout(w, h)

		snap := col.Collect()
		used := snap.DiskUsedPct
		if used < 0 {
			used = 0
		}
		if used > 100 {
			used = 100
		}
		diskPie.Data = []float64{used, 100 - used}

		infoBox.Text = fmt.Sprintf(
			"CPU Topo : %d Core / %d Thread\nCPU Load : %.1f%%\nRAM Load : %.1f%%\n%s\n%s",
			snap.CPUCores,
			snap.CPUThreads,
			snap.CPUUsedPct,
			snap.RAMUsedPct,
			formatAccel("GPU", snap.GPU),
			formatAccel("NPU", snap.NPU),
		)

		netH := h - diskPie.Max.Y
		maxProcs := netH - 5
		if maxProcs < 1 {
			maxProcs = 1
		}
		if maxProcs > len(snap.TopProcs) {
			maxProcs = len(snap.TopProcs)
		}

		var procLines []string
		for i := 0; i < maxProcs; i++ {
			p := snap.TopProcs[i]
			procLines = append(procLines, fmt.Sprintf("  %6d  %-18s %.2f%%", p.PID, p.Name, p.MemPct))
		}
		procsText := "  (tidak ada)"
		if len(procLines) > 0 {
			procsText = strings.Join(procLines, "\n")
		}

		netBox.Text = fmt.Sprintf(
			"Down: %.2f KB/s | Up: %.2f KB/s\nTop Mem:\n%s",
			snap.DownKBps,
			snap.UpKBps,
			procsText,
		)

		ui.Render(diskPie, infoBox, netBox)
	}

	render()
	ticker := time.NewTicker(1 * time.Second).C
	events := ui.PollEvents()
	for {
		select {
		case e := <-events:
			switch e.ID {
			case "q", "<C-c>":
				return
			case "<Resize>":
				render()
			}
		case <-ticker:
			render()
		}
	}
}
func runTUI(col *collector.Collector) {
	if err := ui.Init(); err != nil {
		log.Fatalf("Gagal inisialisasi UI terminal: %v", err)
	}
	defer ui.Close()

	pickColor := func(pct float64) ui.Color {
		switch {
		case pct >= 85:
			return ui.ColorRed
		case pct >= 65:
			return ui.ColorYellow
		default:
			return ui.ColorGreen
		}
	}

	header := widgets.NewParagraph()
	header.BorderStyle.Fg = ui.ColorCyan
	header.TitleStyle.Fg = ui.ColorCyan

	cpuGauge := widgets.NewGauge()
	cpuGauge.Title = " CPU "
	cpuGauge.BarColor = ui.ColorCyan
	cpuGauge.BorderStyle.Fg = ui.ColorBlue

	ramGauge := widgets.NewGauge()
	ramGauge.Title = " RAM "
	ramGauge.BarColor = ui.ColorGreen
	ramGauge.BorderStyle.Fg = ui.ColorBlue

	diskGauge := widgets.NewGauge()
	diskGauge.Title = " Disk (/) "
	diskGauge.BarColor = ui.ColorYellow
	diskGauge.BorderStyle.Fg = ui.ColorBlue

	hwBox := widgets.NewParagraph()
	hwBox.Title = " Hardware & Accelerators "
	hwBox.BorderStyle.Fg = ui.ColorMagenta

	netSpark := widgets.NewSparkline()
	netSpark.Title = "Down KB/s"
	netSpark.LineColor = ui.ColorCyan
	netGroup := widgets.NewSparklineGroup(netSpark)
	netGroup.Title = " Jaringan (Live) "
	netGroup.BorderStyle.Fg = ui.ColorCyan

	procTable := widgets.NewTable()
	procTable.Title = " Top Memori "
	procTable.BorderStyle.Fg = ui.ColorBlue
	procTable.TextStyle = ui.NewStyle(ui.ColorWhite)
	procTable.RowSeparator = false
	procTable.FillRow = true

	var downHist []float64
	var lastSnap collector.Snapshot

	layout := func(w, h int) {
		if w < 40 {
			w = 40
		}
		topH := 4
		gaugeH := 3
		midY := topH + gaugeH
		midH := 7
		if h-midY-midH < 6 {
			midH = maxInt(5, h-midY-6)
		}

		header.SetRect(0, 0, w, topH)

		gw := w / 3
		cpuGauge.SetRect(0, topH, gw, topH+gaugeH)
		ramGauge.SetRect(gw, topH, gw*2, topH+gaugeH)
		diskGauge.SetRect(gw*2, topH, w, topH+gaugeH)

		hwW := w / 2
		if hwW < 34 {
			hwW = w
			hwBox.SetRect(0, midY, w, midY+midH)
			netGroup.SetRect(0, midY+midH, w, midY+midH*2)
			procTable.SetRect(0, midY+midH*2, w, h)
		} else {
			hwBox.SetRect(0, midY, hwW, midY+midH)
			netGroup.SetRect(hwW, midY, w, midY+midH)
			procTable.SetRect(0, midY+midH, w, h)
		}
	}

	formatAccel := func(label string, d collector.DeviceMetric) string {
		if !d.Available {
			return fmt.Sprintf("%-4s : N/A", label)
		}
		base := fmt.Sprintf("%-4s : %s", label, d.Name)
		if d.UtilPct != nil {
			if d.MemPct != nil {
				return fmt.Sprintf("%s  [%.1f%% · VRAM %.1f%%]", base, *d.UtilPct, *d.MemPct)
			}
			return fmt.Sprintf("%s  [%.1f%%]", base, *d.UtilPct)
		}
		return base + "  [aktif]"
	}

	draw := func() {
		w, h := ui.TerminalDimensions()
		layout(w, h)

		s := lastSnap
		header.Text = fmt.Sprintf(
			" sysmon  │  %d Core / %d Thread  │  ↓ %.2f KB/s  ↑ %.2f KB/s  │  %s  │  [q] keluar",
			s.CPUCores, s.CPUThreads, s.DownKBps, s.UpKBps, s.Timestamp.Format("15:04:05"),
		)

		cpuGauge.Percent = clampInt(s.CPUUsedPct)
		cpuGauge.BarColor = pickColor(s.CPUUsedPct)
		cpuGauge.Label = fmt.Sprintf("%.1f%%", s.CPUUsedPct)

		ramGauge.Percent = clampInt(s.RAMUsedPct)
		ramGauge.BarColor = pickColor(s.RAMUsedPct)
		ramGauge.Label = fmt.Sprintf("%.1f%%", s.RAMUsedPct)

		diskGauge.Percent = clampInt(s.DiskUsedPct)
		diskGauge.BarColor = pickColor(s.DiskUsedPct)
		diskGauge.Label = fmt.Sprintf("%.1f%%", s.DiskUsedPct)

		hwBox.Text = fmt.Sprintf(
			" %s\n %s\n\n Tip: pakai -mode web untuk grafik SVG & riwayat penuh",
			formatAccel("GPU", s.GPU),
			formatAccel("NPU", s.NPU),
		)

		netSpark.Title = fmt.Sprintf("↓ %.2f  ↑ %.2f KB/s", s.DownKBps, s.UpKBps)
		netSpark.Data = append([]float64(nil), downHist...)

		rows := [][]string{{"PID", "PROSES", "MEM %"}}
		for _, p := range s.TopProcs {
			rows = append(rows, []string{
				fmt.Sprintf("%d", p.PID),
				p.Name,
				fmt.Sprintf("%.2f%%", p.MemPct),
			})
		}
		if len(rows) == 1 {
			rows = append(rows, []string{"-", "Tidak ada data", "-"})
		}
		procTable.Rows = rows
		procTable.ColumnWidths = []int{9, maxInt(16, w-24), 10}
		procTable.RowStyles[0] = ui.NewStyle(ui.ColorCyan, ui.ColorClear, ui.ModifierBold)

		ui.Render(header, cpuGauge, ramGauge, diskGauge, hwBox, netGroup, procTable)
	}

	tick := func() {
		lastSnap = col.Collect()
		downHist = append(downHist, lastSnap.DownKBps)
		if len(downHist) > 80 {
			downHist = downHist[len(downHist)-80:]
		}
		draw()
	}

	tick()
	ticker := time.NewTicker(1 * time.Second).C
	events := ui.PollEvents()
	for {
		select {
		case e := <-events:
			switch e.ID {
			case "q", "<C-c>":
				return
			case "<Resize>":
				draw()
			}
		case <-ticker:
			tick()
		}
	}
}

func clampInt(v float64) int {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return int(v + 0.5)
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
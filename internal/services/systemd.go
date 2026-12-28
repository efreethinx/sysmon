package services

import (
	"context"
	"errors"
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

type UnitInfo struct {
	Name        string `json:"name"`
	LoadState   string `json:"load_state"`
	ActiveState string `json:"active_state"`
	SubState    string `json:"sub_state"`
	Description string `json:"description"`
	SourcePath  string `json:"source_path"`
	Category    string `json:"category"` // "system" | "app"
	Protected   bool   `json:"protected"`
}

var unitNameRE = regexp.MustCompile(`^[a-zA-Z0-9@._-]+\.service$`)

var protectedUnits = map[string]bool{
	"systemd-journald.service": true,
	"systemd-udevd.service":    true,
	"dbus.service":             true,
	"NetworkManager.service":   true,
	"ssh.service":              true,
	"sshd.service":             true,
}

var (
	pathCacheMu sync.RWMutex
	pathCache   = make(map[string]string)
)

func ListSystemd() ([]UnitInfo, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	out, err := exec.CommandContext(ctx, "systemctl", "list-units",
		"--type=service", "--all", "--no-legend", "--no-pager",
	).Output()
	if err != nil {
		return nil, err
	}

	var units []UnitInfo
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}
		name := fields[0]
		if !unitNameRE.MatchString(name) {
			continue
		}
		desc := ""
		if len(fields) >= 5 {
			desc = strings.Join(fields[4:], " ")
		}

		srcPath := fragmentPathCached(name)
		cat := classifyUnit(name, srcPath)

		units = append(units, UnitInfo{
			Name:        name,
			LoadState:   fields[1],
			ActiveState: fields[2],
			SubState:    fields[3],
			Description: desc,
			SourcePath:  srcPath,
			Category:    cat,
			Protected:   protectedUnits[name],
		})
	}

	units = mergeDisabledUnitFiles(units)

	sort.Slice(units, func(i, j int) bool {
		if units[i].Category != units[j].Category {
			return units[i].Category == "app" // aplikasi tambahan di atas
		}
		return units[i].Name < units[j].Name
	})

	return units, nil
}

func mergeDisabledUnitFiles(units []UnitInfo) []UnitInfo {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	out, err := exec.CommandContext(ctx, "systemctl", "list-unit-files",
		"--type=service", "--no-legend", "--no-pager",
	).Output()
	if err != nil {
		return units
	}

	seen := make(map[string]bool, len(units))
	for _, u := range units {
		seen[u.Name] = true
	}

	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) < 2 {
			continue
		}
		name, state := fields[0], fields[1]
		if !unitNameRE.MatchString(name) || seen[name] {
			continue
		}

		srcPath := fragmentPathCached(name)
		units = append(units, UnitInfo{
			Name:        name,
			LoadState:   "unit-file",
			ActiveState: "inactive",
			SubState:    state,
			Description: "Unit file (" + state + ")",
			SourcePath:  srcPath,
			Category:    classifyUnit(name, srcPath),
			Protected:   protectedUnits[name],
		})
	}

	return units
}

func fragmentPathCached(name string) string {
	pathCacheMu.RLock()
	if p, ok := pathCache[name]; ok {
		pathCacheMu.RUnlock()
		return p
	}
	pathCacheMu.RUnlock()

	p := fragmentPath(name)

	pathCacheMu.Lock()
	pathCache[name] = p
	pathCacheMu.Unlock()
	return p
}

func fragmentPath(name string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()

	out, err := exec.CommandContext(ctx, "systemctl", "show", "-p", "FragmentPath", "--value", name).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func classifyUnit(name, srcPath string) string {
	if strings.HasPrefix(srcPath, "/etc/systemd/system/") || strings.Contains(srcPath, "/docker") {
		return "app"
	}
	if strings.HasPrefix(name, "docker") || strings.HasPrefix(name, "nginx") ||
		strings.HasPrefix(name, "apache") || strings.HasPrefix(name, "mysql") ||
		strings.HasPrefix(name, "mariadb") || strings.HasPrefix(name, "postgresql") ||
		strings.HasPrefix(name, "redis") {
		return "app"
	}
	return "system"
}

func Action(name, action string) error {
	if !unitNameRE.MatchString(name) {
		return errors.New("nama service tidak valid")
	}
	switch action {
	case "start", "stop", "restart":
	default:
		return errors.New("aksi tidak diizinkan")
	}
	if action == "stop" && protectedUnits[name] {
		return errors.New("service sistem kritikal dilindungi dari stop")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, "systemctl", action, name)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return errors.New(strings.TrimSpace(string(out)) + " (" + err.Error() + ")")
	}
	return nil
}
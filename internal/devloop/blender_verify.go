package devloop

import (
	"context"
	"encoding/json"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var renderedFile = regexp.MustCompile(`(?i)[\p{L}\d_-][\p{L}\d_.-]*\.png\b`)

// Validate actual artifacts in Blender. Do not execute a generated validation
// script in the host Python environment or mistake a text export for a render.
func VerifyBlender(ctx context.Context, dir, brief string, notify func(Step)) Result {
	result := Result{}
	add := func(name, out string, ok bool) {
		s := Step{Name: name, Output: out, Status: "passed"}
		if !ok {
			s.Status = "failed"
			s.Code = 1
		}
		result.Steps = append(result.Steps, s)
		if notify != nil {
			notify(s)
		}
	}
	exe := blenderExecutable()
	if exe == "" {
		add("Проверка Blender", "Не найден Blender", false)
		result.Blocked = true
		return result
	}
	names := blendName.FindAllString(brief, -1)
	if len(names) == 0 {
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), ".blend") {
				names = append(names, e.Name())
			}
		}
	}
	if len(names) == 0 {
		add("Проверка Blender", "Не найден ни один сохранённый .blend в work.", false)
		return result
	}
	seen := map[string]bool{}
	for _, name := range names {
		if seen[name] {
			continue
		}
		seen[name] = true
		path := filepath.Join(dir, name)
		if !filepath.IsLocal(name) || !regular(path) {
			add(name, "Нет готовой сцены "+name+" в work", false)
			return result
		}
		if notify != nil {
			notify(Step{Name: "Проверка " + name, Status: "running"})
		}
		b := &Blender{dir: dir, source: path, exe: exe}
		raw, e := b.run(ctx, "")
		var report struct {
			Inventory struct {
				Objects, Lights, Linked int
				Camera, Engine          string
				Roots                   []string
				Resolution              []int
			}
		}
		if e != nil || json.Unmarshal([]byte(raw), &report) != nil || report.Inventory.Objects == 0 {
			add(name, "Сцена пуста или не открывается в Blender", false)
			return result
		}
		inv := report.Inventory
		if strings.Contains(strings.ToLower(name), "final") && len(renderedFile.FindAllString(brief, 1)) > 0 {
			if strings.Contains(strings.ToLower(brief), "eevee") && !strings.Contains(inv.Engine, "EEVEE") {
				add(name, "Ожидался Eevee. Сохранён "+inv.Engine, false)
				return result
			}
			if strings.Contains(strings.ReplaceAll(brief, "x", "×"), "1920×1080") && (len(inv.Resolution) != 3 || inv.Resolution[0] != 1920 || inv.Resolution[1] != 1080 || inv.Resolution[2] != 100) {
				add(name, "Настройки рендера в файле отличаются от 1920×1080 при 100%", false)
				return result
			}
			if inv.Camera == "" || inv.Lights == 0 || inv.Linked != 0 {
				add(name, fmt.Sprintf("Проверьте камеру (%s), освещение (%d) и внешние библиотеки (%d)", inv.Camera, inv.Lights, inv.Linked), false)
				return result
			}
			for _, root := range requiredRoots(dir) {
				found := false
				for _, n := range inv.Roots {
					if n == root {
						found = true
						break
					}
				}
				if !found {
					add(name, "В финальной сцене отсутствует корневой объект "+root, false)
					return result
				}
			}
		}
		add(name, fmt.Sprintf("Объектов %d, камера %s, источников света %d, внешних библиотек %d", inv.Objects, inv.Camera, inv.Lights, inv.Linked), true)
	}
	for _, name := range renderedFile.FindAllString(brief, -1) {
		if seen[name] {
			continue
		}
		seen[name] = true
		path := filepath.Join(dir, name)
		if !filepath.IsLocal(name) || !regular(path) {
			add(name, "Не найден PNG в work", false)
			return result
		}
		f, err := os.Open(path)
		if err != nil {
			add(name, "Не удаётся открыть PNG", false)
			return result
		}
		cfg, err := png.DecodeConfig(f)
		if err == nil && cfg.Width > 0 && cfg.Height > 0 && cfg.Width <= 8192 && cfg.Height <= 8192 {
			_, err = f.Seek(0, 0)
			if err == nil {
				_, err = png.Decode(f)
			}
		} else if err == nil {
			err = fmt.Errorf("размер превышает лимит проверки")
		}
		f.Close()
		if err != nil {
			add(name, "Не удалось проверить PNG", false)
			return result
		}
		size := fmt.Sprintf("%d×%d", cfg.Width, cfg.Height)
		if strings.Contains(strings.ReplaceAll(brief, "x", "×"), "1920×1080") && size != "1920×1080" {
			add(name, "Ожидалось 1920×1080, получено "+size, false)
			return result
		}
		add(name, "PNG · "+size, true)
	}
	result.Passed = ctx.Err() == nil
	return result
}

func requiredRoots(dir string) []string {
	var names []string
	entries, _ := os.ReadDir(dir)
	type asset struct{ Name string }
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), "_manifest.json") {
			continue
		}
		f, e := entry.Info()
		if e != nil || !f.Mode().IsRegular() || f.Size() > 1<<20 {
			continue
		}
		body, e := os.ReadFile(filepath.Join(dir, entry.Name()))
		if e != nil {
			continue
		}
		var a []asset
		if json.Unmarshal(body, &a) != nil {
			var data struct{ Assets []asset }
			if json.Unmarshal(body, &data) != nil {
				continue
			}
			a = data.Assets
		}
		for _, o := range a {
			if o.Name != "" {
				names = append(names, o.Name)
			}
		}
	}
	return names
}

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Cifras generales de una app, sacadas de sus archivos en apps/<nombre>/data (solo lectura).
// Se muestran únicamente en la consola del panel: el túnel es público y no deben salir por HTTP.
type Stats struct {
	Registrados, Altas7, Altas30 int
	Activos1, Activos7           int // cuentas con alguna sesión abierta usada en ese plazo
	Contenido                    []string
}

// datosApp reúne los campos que interesan de core.json. Mis cuentas y Mis pendientes
// guardan las sesiones en "sessions"; Mi Pizarra, en "sesiones".
type datosApp struct {
	Users []struct {
		Creado int64 `json:"creado"`
	} `json:"users"`
	Sessions []struct {
		UID   int64 `json:"user_id"`
		Visto int64 `json:"visto"`
	} `json:"sessions"`
	Sesiones []struct {
		UID   int64 `json:"uid"`
		Visto int64 `json:"visto"`
	} `json:"sesiones"`
	Pizarras []registro `json:"pizarras"`
}

type registro struct {
	Borrado int64  `json:"borrado"`
	Borrada int64  `json:"borrada"`
	Hecha   bool   `json:"hecha"`
	Enlace  string `json:"enlace"`
}

func leerJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

func leerStats(dir string, ahora time.Time) (Stats, error) {
	var s Stats
	var d datosApp
	if err := leerJSON(filepath.Join(dir, "core.json"), &d); err != nil {
		return s, err
	}
	desde := func(dias int) int64 { return ahora.AddDate(0, 0, -dias).UnixMilli() }
	s.Registrados = len(d.Users)
	for _, u := range d.Users {
		if u.Creado >= desde(7) {
			s.Altas7++
		}
		if u.Creado >= desde(30) {
			s.Altas30++
		}
	}
	visto := map[int64]int64{}
	for _, x := range d.Sessions {
		visto[x.UID] = max(visto[x.UID], x.Visto)
	}
	for _, x := range d.Sesiones {
		visto[x.UID] = max(visto[x.UID], x.Visto)
	}
	for _, t := range visto {
		if t >= desde(1) {
			s.Activos1++
		}
		if t >= desde(7) {
			s.Activos7++
		}
	}

	if existe(filepath.Join(dir, "mov")) {
		n, _, err := contarRegistros(filepath.Join(dir, "mov"))
		if err != nil {
			return s, err
		}
		s.Contenido = append(s.Contenido, fmt.Sprintf("movimientos: %d", n))
	}
	if existe(filepath.Join(dir, "tareas")) {
		n, hechas, err := contarRegistros(filepath.Join(dir, "tareas"))
		if err != nil {
			return s, err
		}
		s.Contenido = append(s.Contenido, fmt.Sprintf("tareas: %d (%d hechas)", n, hechas))
	}
	if existe(filepath.Join(dir, "pizarras")) {
		n, compartidas := 0, 0
		for _, p := range d.Pizarras {
			if p.Borrada != 0 {
				continue
			}
			n++
			if p.Enlace != "" {
				compartidas++
			}
		}
		s.Contenido = append(s.Contenido, fmt.Sprintf("pizarras: %d (%d compartidas)", n, compartidas))
	}
	return s, nil
}

func existe(path string) bool { _, err := os.Stat(path); return err == nil }

// contarRegistros cuenta lo que hay en los archivos <usuario>.json de una carpeta, sin lo borrado.
func contarRegistros(dir string) (total, hechas int, err error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		return 0, 0, err
	}
	for _, f := range files {
		if strings.HasPrefix(filepath.Base(f), ".") {
			continue
		}
		var rs []registro
		if err := leerJSON(f, &rs); err != nil {
			return 0, 0, err
		}
		for _, r := range rs {
			if r.Borrado != 0 {
				continue
			}
			total++
			if r.Hecha {
				hechas++
			}
		}
	}
	return total, hechas, nil
}

func (h *Hub) estadisticas() {
	logf("Estadísticas (cuentas por app; una persona puede tener cuenta en varias)")
	for _, p := range h.list() {
		p.mu.Lock()
		titulo, dir := p.svc.Titulo, filepath.Join(p.dir, "data")
		p.mu.Unlock()
		s, err := leerStats(dir, time.Now())
		if errors.Is(err, os.ErrNotExist) {
			logf("  %s: todavía no tiene datos", titulo)
			continue
		}
		if err != nil {
			logf("  %s: no pude leer sus datos: %v", titulo, err)
			continue
		}
		logf("  %s: %d registrados · altas: %d en 7 días, %d en 30 · activos: %d en 24 h, %d en 7 días", titulo, s.Registrados, s.Altas7, s.Altas30, s.Activos1, s.Activos7)
		if len(s.Contenido) > 0 {
			logf("      %s", strings.Join(s.Contenido, " · "))
		}
	}
}

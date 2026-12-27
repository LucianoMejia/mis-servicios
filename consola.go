package main

import (
	"bufio"
	"io"
	"strings"
	"syscall"
)

// Órdenes que se pueden escribir en la consola del panel.
func (h *Hub) console(r io.Reader) {
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		f := strings.Fields(strings.ToLower(sc.Text()))
		if len(f) == 0 {
			continue
		}
		arg := ""
		if len(f) > 1 {
			arg = f[1]
		}
		switch f[0] {
		case "ayuda", "help", "?":
			logf("Órdenes: estado · estadisticas · tunel · reiniciar <app|todo> · actualizar · lista · detener")
		case "estado", "status":
			logf("Mis servicios %s · túnel: %s", version, orDash2(h.tunnel.URL(), "aún sin dirección"))
			for _, p := range h.list() {
				i := p.info()
				logf("  %-12s %-12s %s  %s", i.Nombre, i.Estado, orDash(i.Version), i.Ruta)
			}
		case "estadisticas", "estadísticas", "stats":
			h.estadisticas()
		case "tunel", "túnel":
			if u := h.tunnel.URL(); u != "" {
				logf("Dirección https pública: %s", u)
				for _, p := range h.list() {
					logf("  %s/%s/", u, p.name())
				}
			} else {
				logf("El túnel todavía no tiene dirección.")
			}
		case "reiniciar", "restart":
			n := 0
			for _, p := range h.list() {
				if arg == "" || arg == "todo" || arg == "todos" || arg == p.name() {
					p.send("reiniciar")
					n++
				}
			}
			if n == 0 {
				logf("No conozco el servicio %q. Escribe «estado» para ver la lista.", arg)
			}
		case "actualizar", "update":
			logf("Buscando versiones nuevas…")
			go func() { h.refreshConfig(); h.checkUpdates(h.ctx); h.checkSelfUpdate(h.ctx) }()
		case "lista":
			go h.refreshConfig()
		case "detener", "stop", "exit", "salir":
			syscall.Kill(syscall.Getpid(), syscall.SIGTERM)
		default:
			logf("No entendí «%s». Escribe «ayuda».", sc.Text())
		}
	}
}

func orDash2(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

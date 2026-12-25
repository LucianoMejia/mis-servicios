package main

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
)

// checkSelfUpdate baja la versión nueva del propio servidor central y se relanza con ella.
// Las apps se detienen un momento y el túnel cambia de dirección (las páginas se republican solas).
func (h *Hub) checkSelfUpdate(ctx context.Context) {
	if version == "dev" {
		return
	}
	tag, err := latestTag(ctx, hubRepo)
	if err != nil || tag == version {
		return
	}
	exe, err := os.Executable()
	if err != nil {
		return
	}
	exe, _ = filepath.EvalSymlinks(exe)
	logf("Versión nueva del servidor central: %s → %s", version, tag)
	if err := download(ctx, hubRepo, tag, "servicios", exe+".new"); err != nil {
		logf("No pude bajarla: %v", err)
		return
	}
	h.execNew = exe
	h.keepTunnel = true
	select {
	case h.restartSelf <- struct{}{}:
	default:
	}
}

func (h *Hub) reexec() {
	exe := h.execNew
	if err := os.Rename(exe+".new", exe); err != nil {
		logf("No pude instalar la versión nueva: %v", err)
		os.Exit(1)
	}
	logf("Relanzando con la versión nueva…")
	if err := syscall.Exec(exe, os.Args, os.Environ()); err != nil {
		logf("No pude relanzarme: %v", err)
		os.Exit(1)
	}
}

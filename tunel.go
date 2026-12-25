package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Un solo túnel https gratis de Cloudflare (sin cuenta ni dominio) para todas las apps.
// La dirección https://xxxx.trycloudflare.com queda en data/tunel.txt; los workflows de
// GitHub Pages la leen de ahí y le agregan /<nombre>.

var tunnelURLRe = regexp.MustCompile(`https://[a-z0-9-]+\.trycloudflare\.com`)

type Tunnel struct {
	mu  sync.Mutex
	url string
}

func (t *Tunnel) URL() string  { t.mu.Lock(); defer t.mu.Unlock(); return t.url }
func (t *Tunnel) set(u string) { t.mu.Lock(); t.url = u; t.mu.Unlock() }

var tunnelFile = filepath.Join(dataDir, "tunel.txt")

func (h *Hub) startTunnel(ctx context.Context) {
	if envOr("TUNNEL", "quick") != "quick" {
		os.Remove(tunnelFile)
		logf("Túnel https apagado (TUNNEL=%s)", os.Getenv("TUNNEL"))
		return
	}
	wait := 5 * time.Second
	for ctx.Err() == nil {
		started := time.Now()
		if err := h.runTunnel(ctx); err != nil && ctx.Err() == nil {
			logf("Túnel https: %v", err)
		}
		h.tunnel.set("")
		if ctx.Err() != nil {
			return
		}
		if time.Since(started) > 10*time.Minute {
			wait = 5 * time.Second
		}
		logf("Túnel https: reintento en %s", wait)
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = min(wait*2, 5*time.Minute)
	}
}

// runTunnel mantiene cloudflared corriendo. El proceso escribe en data/cloudflared.log y su PID queda en
// data/cloudflared.pid: así, cuando el servidor central se actualiza a sí mismo (se relanza con exec, mismo PID),
// adopta el túnel que ya estaba y la dirección https no cambia.
func (h *Hub) runTunnel(ctx context.Context) error {
	pid, url := h.adoptTunnel()
	logPath := filepath.Join(dataDir, "cloudflared.log")
	if pid == 0 {
		os.Remove(tunnelFile) // túnel nuevo: dirección nueva
		bin, err := ensureCloudflared(ctx)
		if err != nil {
			return err
		}
		lf, err := os.OpenFile(logPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
		if err != nil {
			return err
		}
		home, _ := filepath.Abs(dataDir)
		cmd := exec.Command(bin, "tunnel", "--no-autoupdate", "--protocol", "http2", "--url", "http://127.0.0.1:"+h.port)
		cmd.Env = append(os.Environ(), "HOME="+home)
		cmd.Stdout, cmd.Stderr = lf, lf
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		err = cmd.Start()
		lf.Close()
		if err != nil {
			return err
		}
		pid = cmd.Process.Pid
		os.WriteFile(tunnelPIDFile, []byte(strconv.Itoa(pid)+"\n"), 0o644)
	} else {
		logf("Túnel https: sigo con el mismo de antes (%s), la dirección no cambia", url)
	}
	if url != "" {
		h.publishTunnel(url)
	}
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			if !h.keepTunnel {
				syscall.Kill(pid, syscall.SIGTERM)
				reapWait(pid, 5*time.Second)
				os.Remove(tunnelPIDFile)
			}
			return nil
		case <-tick.C:
		}
		if exited(pid) {
			os.Remove(tunnelPIDFile)
			return fmt.Errorf("cloudflared se detuvo")
		}
		if h.tunnel.URL() == "" {
			if b, err := os.ReadFile(logPath); err == nil {
				if u := tunnelURLRe.FindString(string(b)); u != "" {
					h.publishTunnel(u)
				}
			}
		}
	}
}

var tunnelPIDFile = filepath.Join(dataDir, "cloudflared.pid")

func (h *Hub) publishTunnel(u string) {
	h.tunnel.set(u)
	os.WriteFile(tunnelFile, []byte(u+"\n"), 0o644)
	logf("Dirección https pública: %s", u)
	for _, p := range h.list() {
		logf("  %s → %s/%s/", p.info().Titulo, u, p.name())
	}
}

// adoptTunnel recupera el cloudflared que dejó corriendo la versión anterior del servidor central.
func (h *Hub) adoptTunnel() (int, string) {
	b, err := os.ReadFile(tunnelPIDFile)
	if err != nil {
		return 0, ""
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	if pid <= 0 || exited(pid) {
		os.Remove(tunnelPIDFile)
		return 0, ""
	}
	cl, _ := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	if !strings.Contains(string(cl), "cloudflared") || !strings.Contains(string(cl), "127.0.0.1:"+h.port) {
		os.Remove(tunnelPIDFile)
		return 0, ""
	}
	u, _ := os.ReadFile(tunnelFile)
	return pid, tunnelURLRe.FindString(string(u))
}

// exited dice si el proceso terminó (y lo recoge si era hijo nuestro, aunque lo haya lanzado la versión anterior).
func exited(pid int) bool {
	var ws syscall.WaitStatus
	wpid, err := syscall.Wait4(pid, &ws, syscall.WNOHANG, nil)
	if wpid == pid {
		return true
	}
	if err == syscall.ECHILD { // no es hijo nuestro: mirar si sigue existiendo
		return syscall.Kill(pid, 0) != nil
	}
	return false
}

func reapWait(pid int, d time.Duration) {
	end := time.Now().Add(d)
	for time.Now().Before(end) {
		if exited(pid) {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	syscall.Kill(pid, syscall.SIGKILL)
	exited(pid)
}

func cloudflaredPath() string {
	if p, err := exec.LookPath("cloudflared"); err == nil {
		return p
	}
	if wd, err := os.Getwd(); err == nil {
		return filepath.Join(wd, "cloudflared")
	}
	return "./cloudflared"
}

func ensureCloudflared(ctx context.Context) (string, error) {
	p := cloudflaredPath()
	if isELF(p) {
		return p, nil
	}
	url := fmt.Sprintf("https://github.com/cloudflare/cloudflared/releases/latest/download/cloudflared-linux-%s", runtime.GOARCH)
	logf("Descargando cloudflared para el túnel https…")
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	res, err := (&http.Client{Timeout: 5 * time.Minute}).Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return "", fmt.Errorf("descarga de cloudflared: %s", res.Status)
	}
	tmp := p + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return "", err
	}
	_, err = io.Copy(f, io.LimitReader(res.Body, 200<<20))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil && !isELF(tmp) {
		err = fmt.Errorf("el archivo descargado no es un ejecutable de Linux")
	}
	if err != nil {
		os.Remove(tmp)
		return "", err
	}
	return p, os.Rename(tmp, p)
}

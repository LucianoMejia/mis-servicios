package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sync"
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

func (h *Hub) runTunnel(ctx context.Context) error {
	os.Remove(tunnelFile) // la dirección cambia en cada arranque
	bin, err := ensureCloudflared(ctx)
	if err != nil {
		return err
	}
	home, _ := filepath.Abs(dataDir)
	cmd := exec.CommandContext(ctx, bin, "tunnel", "--no-autoupdate", "--protocol", "http2", "--url", "http://127.0.0.1:"+h.port)
	cmd.Env = append(os.Environ(), "HOME="+home)
	out, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	cmd.Stdout = cmd.Stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	sc := bufio.NewScanner(out)
	for sc.Scan() {
		if u := tunnelURLRe.FindString(sc.Text()); u != "" && h.tunnel.URL() == "" {
			h.tunnel.set(u)
			os.WriteFile(tunnelFile, []byte(u+"\n"), 0o644)
			logf("Dirección https pública: %s", u)
			for _, p := range h.list() {
				logf("  %s → %s/%s/", p.info().Titulo, u, p.name())
			}
		}
	}
	return cmd.Wait()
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

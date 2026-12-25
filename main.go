// Mis servicios: un solo servidor del panel (Pterodactyl / Calagopus) que corre varias apps.
//
//   - Cada app vive en apps/<nombre>/ y se publica en https://<túnel>/<nombre>/.
//   - Un solo túnel https gratis de Cloudflare para todas (su dirección queda en data/tunel.txt).
//   - Las apps se bajan y se actualizan solas desde sus Releases de GitHub, una por una, sin reiniciar las demás.
//   - La lista de apps está en servicios.json del repositorio: para añadir una, se agrega ahí.
package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
)

var (
	version   = "dev"
	commit    = ""
	buildDate = ""
)

const (
	appsDir    = "apps"
	dataDir    = "data"
	configFile = "servicios.json"
)

var (
	hubRepo   = envOr("HUB_REPO", "LucianoMejia/mis-servicios")
	configURL = envOr("CONFIG_URL", "https://raw.githubusercontent.com/"+envOr("HUB_REPO", "LucianoMejia/mis-servicios")+"/main/servicios.json")
)

type Hub struct {
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu    sync.Mutex
	procs map[string]*Proc
	cfg   Config

	tunnel  Tunnel
	started time.Time
	port    string

	restartSelf chan struct{}
	execNew     string // ruta del ejecutable nuevo del propio servidor, si hay que relanzarse
	keepTunnel  bool   // al relanzarse, el túnel sigue abierto y conserva su dirección
}

func envOr(k, d string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return d
}

func main() {
	port := envOr("SERVER_PORT", envOr("PORT", "8080"))
	logf("Mis servicios %s (%s/%s) en el puerto %s", version, runtime.GOOS, runtime.GOARCH, port)
	os.MkdirAll(appsDir, 0o755)
	os.MkdirAll(dataDir, 0o755)

	ctx, cancel := context.WithCancel(context.Background())
	h := &Hub{ctx: ctx, cancel: cancel, procs: map[string]*Proc{}, started: time.Now(), port: port, restartSelf: make(chan struct{}, 1)}

	srv := &http.Server{Addr: ":" + port, Handler: h.handler(), ReadHeaderTimeout: 15 * time.Second}
	go func() {
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			logf("No pude abrir el puerto %s: %v", port, err)
			os.Exit(1)
		}
	}()

	h.apply(loadLocalConfig())
	h.goLoop(h.startTunnel)
	h.goLoop(h.configLoop)
	h.goLoop(h.updateLoop)
	go h.console(os.Stdin)

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	select {
	case <-sig:
	case <-h.restartSelf:
	}
	h.shutdown(srv)
	if h.execNew != "" {
		h.reexec()
	}
	logf("Apagado.")
}

func (h *Hub) goLoop(f func(context.Context)) {
	h.wg.Add(1)
	go func() { defer h.wg.Done(); f(h.ctx) }()
}

// apply arranca, cambia o detiene servicios para que coincidan con la lista.
func (h *Hub) apply(c Config) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.cfg = c
	want := map[string]Servicio{}
	for _, s := range c.Servicios {
		if !s.Apagado {
			want[s.Nombre] = s
		}
	}
	for name, p := range h.procs {
		if _, ok := want[name]; !ok {
			logf("[%s] ya no está en la lista (o está apagado): lo detengo. Sus archivos se quedan en %s/%s.", name, appsDir, name)
			p.send("detener")
			delete(h.procs, name)
		}
	}
	for name, s := range want {
		if p, ok := h.procs[name]; ok {
			p.mu.Lock()
			changed := fmt.Sprint(p.svc) != fmt.Sprint(s)
			p.svc = s
			p.mu.Unlock()
			if changed {
				logf("[%s] cambió su configuración: lo reinicio", name)
				p.send("reiniciar")
			}
			continue
		}
		p := newProc(s)
		h.procs[name] = p
		h.wg.Add(1)
		go func() { defer h.wg.Done(); p.run(h.ctx) }()
	}
}

func (h *Hub) proc(name string) *Proc {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.procs[name]
}

func (h *Hub) list() []*Proc {
	h.mu.Lock()
	defer h.mu.Unlock()
	ps := make([]*Proc, 0, len(h.procs))
	for _, p := range h.procs {
		ps = append(ps, p)
	}
	sort.Slice(ps, func(i, j int) bool { return ps[i].name() < ps[j].name() })
	return ps
}

// configLoop vuelve a leer servicios.json del repositorio cada 5 minutos.
func (h *Hub) configLoop(ctx context.Context) {
	for {
		h.refreshConfig()
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Minute):
		}
	}
}

func (h *Hub) refreshConfig() {
	c, raw, err := fetchConfig(configURL)
	if err != nil {
		logf("No pude leer la lista de servicios de GitHub: %v (sigo con la que tengo)", err)
		return
	}
	old, _ := os.ReadFile(configFile)
	if string(old) != string(raw) {
		os.WriteFile(configFile, raw, 0o644)
	}
	h.mu.Lock()
	same := fmt.Sprint(h.cfg) == fmt.Sprint(c)
	h.mu.Unlock()
	if !same {
		logf("Lista de servicios actualizada (%d)", len(c.Servicios))
		h.apply(c)
	}
}

// updateLoop revisa cada 2 minutos si hay Releases nuevas de las apps y, cada 10, del propio servidor.
func (h *Hub) updateLoop(ctx context.Context) {
	n := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Minute):
		}
		h.checkUpdates(ctx)
		if n++; n%5 == 0 {
			h.checkSelfUpdate(ctx)
		}
	}
}

func (h *Hub) checkUpdates(ctx context.Context) {
	for _, p := range h.list() {
		p.mu.Lock()
		repo, bin, cur, bad := p.svc.Repo, p.svc.Binario, p.version, p.badTag
		p.mu.Unlock()
		tag, err := latestTag(ctx, repo)
		if err != nil || tag == cur || tag == bad {
			continue
		}
		logf("[%s] hay versión nueva: %s → %s", p.name(), orDash(cur), tag)
		if err := download(ctx, repo, tag, bin, p.binPath()+".new"); err != nil {
			logf("[%s] no pude bajar %s: %v", p.name(), tag, err)
			continue
		}
		os.WriteFile(p.dir+"/version.new", []byte(tag+"\n"), 0o644)
		p.send("actualizar")
	}
}

func (h *Hub) shutdown(srv *http.Server) {
	logf("Deteniendo los servicios…")
	sctx, c := context.WithTimeout(context.Background(), 10*time.Second)
	srv.Shutdown(sctx)
	c()
	h.cancel()
	done := make(chan struct{})
	go func() { h.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		logf("Algunos servicios no terminaron a tiempo")
	}
}

var logMu sync.Mutex

func logf(format string, a ...any) { logRaw(fmt.Sprintf(format, a...)) }

func logRaw(s string) {
	logMu.Lock()
	fmt.Fprintf(os.Stdout, "%s %s\n", time.Now().Format("15:04:05"), s)
	logMu.Unlock()
}

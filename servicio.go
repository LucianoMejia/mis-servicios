package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Proc es un servicio corriendo bajo el servidor central: su carpeta es apps/<nombre>/
// (ejecutable, version.txt, .env opcional y data/), escucha en un puerto interno
// y el servidor central le pasa las peticiones de /<nombre>/.
type Proc struct {
	dir string

	mu       sync.Mutex
	svc      Servicio
	port     int
	estado   string // arrancando, en marcha, reiniciando, detenido, error: …
	version  string
	desde    time.Time
	caidas   int
	badTag   string // versión que no arrancó: no se vuelve a intentar hasta que salga otra
	cmdAlive bool

	ctl chan string // "reiniciar", "actualizar", "detener"
}

func newProc(s Servicio) *Proc {
	dir := filepath.Join(appsDir, s.Nombre)
	v, _ := os.ReadFile(filepath.Join(dir, "version.txt"))
	return &Proc{dir: dir, svc: s, estado: "detenido", version: strings.TrimSpace(string(v)), ctl: make(chan string, 4)}
}

func (p *Proc) name() string { p.mu.Lock(); defer p.mu.Unlock(); return p.svc.Nombre }

func (p *Proc) binPath() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return filepath.Join(p.dir, p.svc.Binario)
}

func (p *Proc) set(f func(p *Proc)) { p.mu.Lock(); f(p); p.mu.Unlock() }

// target devuelve el puerto interno si el servicio está atendiendo.
func (p *Proc) target() (int, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.port, p.estado == "en marcha"
}

type ProcInfo struct {
	Nombre  string `json:"nombre"`
	Titulo  string `json:"titulo"`
	Ruta    string `json:"ruta"`
	Estado  string `json:"estado"`
	Version string `json:"version"`
	Desde   string `json:"desde,omitempty"`
}

func (p *Proc) info() ProcInfo {
	p.mu.Lock()
	defer p.mu.Unlock()
	i := ProcInfo{Nombre: p.svc.Nombre, Titulo: p.svc.Titulo, Ruta: "/" + p.svc.Nombre + "/", Estado: p.estado, Version: p.version}
	if !p.desde.IsZero() && p.estado == "en marcha" {
		i.Desde = p.desde.Format(time.RFC3339)
	}
	return i
}

func (p *Proc) send(cmd string) {
	select {
	case p.ctl <- cmd:
	default:
	}
}

// run mantiene vivo el servicio hasta que ctx se cancele o llegue "detener".
func (p *Proc) run(ctx context.Context) {
	wait := 2 * time.Second
	for ctx.Err() == nil {
		if err := p.ensureBinary(ctx); err != nil {
			p.set(func(p *Proc) { p.estado = "error: " + err.Error() })
			logf("[%s] %v; reintento en 1 minuto", p.name(), err)
			if !p.sleep(ctx, time.Minute) {
				return
			}
			continue
		}
		p.applyPending()
		started := time.Now()
		cmd, done, err := p.start(ctx)
		if err != nil {
			p.set(func(p *Proc) { p.estado = "error: " + err.Error() })
			logf("[%s] no arrancó: %v", p.name(), err)
		} else {
			stop, reason := p.waitFor(ctx, cmd, done)
			if stop {
				p.set(func(p *Proc) { p.estado = "detenido" })
				return
			}
			if reason != "" { // reinicio pedido (actualización o consola): sin espera
				wait = 2 * time.Second
				continue
			}
		}
		// Se cayó solo.
		if time.Since(started) > 5*time.Minute {
			wait = 2 * time.Second
			p.set(func(p *Proc) { p.caidas = 0 })
		}
		p.set(func(p *Proc) { p.caidas++; p.estado = "reiniciando" })
		if p.rollbackIfBroken() {
			wait = 2 * time.Second
		}
		logf("[%s] se detuvo; vuelvo a arrancarlo en %s", p.name(), wait)
		if !p.sleep(ctx, wait) {
			return
		}
		wait = min(wait*2, 2*time.Minute)
	}
}

func (p *Proc) sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return false
		case c := <-p.ctl:
			if c == "detener" {
				return false
			}
			return true // reiniciar o actualizar: no esperar más
		case <-t.C:
			return true
		}
	}
}

// waitFor espera a que el proceso termine o llegue una orden. Devuelve stop=true si hay que dejarlo apagado.
func (p *Proc) waitFor(ctx context.Context, cmd *exec.Cmd, done <-chan error) (stop bool, reason string) {
	for {
		select {
		case err := <-done:
			p.set(func(p *Proc) { p.cmdAlive = false })
			if err != nil && ctx.Err() == nil {
				logf("[%s] terminó: %v", p.name(), err)
			}
			return ctx.Err() != nil, ""
		case <-ctx.Done():
			stopCmd(cmd, done)
			return true, ""
		case c := <-p.ctl:
			p.set(func(p *Proc) { p.estado = "reiniciando" })
			stopCmd(cmd, done)
			p.set(func(p *Proc) { p.cmdAlive = false })
			if c == "detener" {
				return true, ""
			}
			return false, c
		}
	}
}

func stopCmd(cmd *exec.Cmd, done <-chan error) {
	if cmd.Process == nil {
		return
	}
	cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		cmd.Process.Kill()
		<-done
	}
}

// ensureBinary baja la última Release si el servicio todavía no tiene ejecutable.
func (p *Proc) ensureBinary(ctx context.Context) error {
	if err := os.MkdirAll(filepath.Join(p.dir, "data"), 0o755); err != nil {
		return err
	}
	bin := p.binPath()
	if isELF(bin) || isELF(bin+".new") {
		return nil
	}
	p.mu.Lock()
	repo, name := p.svc.Repo, p.svc.Binario
	p.mu.Unlock()
	tag, err := latestTag(ctx, repo)
	if err != nil {
		return err
	}
	logf("[%s] bajando %s %s…", p.name(), repo, tag)
	if err := download(ctx, repo, tag, name, bin+".new"); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(p.dir, "version.new"), []byte(tag+"\n"), 0o644)
}

// applyPending pone en su lugar una versión nueva que esté esperando (<binario>.new),
// guardando la anterior como <binario>.prev por si la nueva no arranca.
func (p *Proc) applyPending() {
	bin := p.binPath()
	if !isELF(bin + ".new") {
		return
	}
	if isELF(bin) {
		os.Rename(bin, bin+".prev")
		if b, err := os.ReadFile(filepath.Join(p.dir, "version.txt")); err == nil {
			os.WriteFile(filepath.Join(p.dir, "version.prev"), b, 0o644)
		}
	}
	if err := os.Rename(bin+".new", bin); err != nil {
		logf("[%s] no pude instalar la versión nueva: %v", p.name(), err)
		return
	}
	os.Chmod(bin, 0o755)
	v := ""
	if b, err := os.ReadFile(filepath.Join(p.dir, "version.new")); err == nil {
		v = strings.TrimSpace(string(b))
		os.WriteFile(filepath.Join(p.dir, "version.txt"), b, 0o644)
		os.Remove(filepath.Join(p.dir, "version.new"))
	}
	p.set(func(p *Proc) { p.version = v; p.caidas = 0 })
	if v != "" {
		logf("[%s] versión %s instalada", p.name(), v)
	}
}

// rollbackIfBroken vuelve a la versión anterior si la nueva se cae varias veces seguidas al arrancar.
func (p *Proc) rollbackIfBroken() bool {
	p.mu.Lock()
	caidas, v := p.caidas, p.version
	p.mu.Unlock()
	bin := p.binPath()
	if caidas < 3 || !isELF(bin+".prev") {
		return false
	}
	if err := os.Rename(bin+".prev", bin); err != nil {
		return false
	}
	prev := ""
	if b, err := os.ReadFile(filepath.Join(p.dir, "version.prev")); err == nil {
		prev = strings.TrimSpace(string(b))
		os.WriteFile(filepath.Join(p.dir, "version.txt"), b, 0o644)
	}
	p.set(func(p *Proc) { p.badTag = v; p.version = prev; p.caidas = 0 })
	logf("[%s] la versión %s no arranca; vuelvo a la anterior (%s)", p.name(), v, prev)
	return true
}

func (p *Proc) start(ctx context.Context) (*exec.Cmd, <-chan error, error) {
	port, err := freePort()
	if err != nil {
		return nil, nil, err
	}
	p.mu.Lock()
	svc := p.svc
	p.port, p.estado = port, "arrancando"
	p.mu.Unlock()
	dataDir, _ := filepath.Abs(filepath.Join(p.dir, "data"))
	bin, _ := filepath.Abs(p.binPath())
	cmd := exec.Command(bin)
	cmd.Dir = p.dir
	cmd.Env = childEnv(os.Environ(), svc, port, dataDir)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, nil, err
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		return nil, nil, err
	}
	p.set(func(p *Proc) { p.cmdAlive = true })
	go pipeLogs(svc.Nombre, out)
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	// Espera a que abra el puerto.
	ready := make(chan bool, 1)
	go func() {
		deadline := time.Now().Add(45 * time.Second)
		for time.Now().Before(deadline) && ctx.Err() == nil {
			c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), time.Second)
			if err == nil {
				c.Close()
				ready <- true
				return
			}
			p.mu.Lock()
			alive := p.cmdAlive
			p.mu.Unlock()
			if !alive {
				break
			}
			time.Sleep(300 * time.Millisecond)
		}
		ready <- false
	}()
	select {
	case ok := <-ready:
		if !ok {
			stopCmd(cmd, done)
			return nil, nil, errors.New("no abrió su puerto a tiempo")
		}
	case err := <-done:
		p.set(func(p *Proc) { p.cmdAlive = false })
		if err == nil {
			err = errors.New("terminó al arrancar")
		}
		return nil, nil, err
	}
	p.set(func(p *Proc) { p.estado = "en marcha"; p.desde = time.Now() })
	logf("[%s] en marcha (%s)", svc.Nombre, orDash(p.info().Version))
	return cmd, done, nil
}

func orDash(s string) string {
	if s == "" {
		return "versión sin anotar"
	}
	return s
}

// childEnv arma las variables del servicio: las del servidor menos las reservadas, más las suyas.
func childEnv(base []string, s Servicio, port int, dataDir string) []string {
	env := make([]string, 0, len(base)+len(s.Env)+5)
	for _, kv := range base {
		k, _, _ := strings.Cut(kv, "=")
		if reservadas[k] || s.Env[k] != "" || k == "TRUST_PROXY" || k == "ALLOWED_ORIGINS" || k == "PAGES_URL" || k == "PUBLIC_URL" {
			continue
		}
		env = append(env, kv)
	}
	for k, v := range s.Env {
		env = append(env, k+"="+v)
	}
	if s.Env["TRUST_PROXY"] == "" {
		// Solo el servidor central les habla (escuchan en 127.0.0.1): la IP real viene en CF-Connecting-IP / X-Forwarded-For.
		env = append(env, "TRUST_PROXY=true")
	}
	return append(env,
		fmt.Sprintf("SERVER_PORT=%d", port),
		"HOST=127.0.0.1",
		"DATA_DIR="+dataDir,
		"TUNNEL=off",
	)
}

func freePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

func pipeLogs(name string, r io.Reader) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		logRaw("[" + name + "] " + sc.Text())
	}
}

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestParseConfig(t *testing.T) {
	if _, err := parseConfig(defaultConfig); err != nil {
		t.Fatalf("servicios.json del repo: %v", err)
	}
	bad := []string{
		`{"servicios":[{"nombre":"Cuentas","repo":"a/b","binario":"x"}]}`,
		`{"servicios":[{"nombre":"salud","repo":"a/b","binario":"x"}]}`,
		`{"servicios":[{"nombre":"a","repo":"a/b","binario":"x"},{"nombre":"a","repo":"a/b","binario":"x"}]}`,
		`{"servicios":[{"nombre":"a","repo":"nope","binario":"x"}]}`,
		`{"servicios":[{"nombre":"a","repo":"a/b","binario":"x","env":{"DATA_DIR":"/"}}]}`,
		`{"servicios":[{"nombre":"a","repo":"a/b","binario":"../x"}]}`,
	}
	for _, b := range bad {
		if _, err := parseConfig([]byte(b)); err == nil {
			t.Errorf("debería fallar: %s", b)
		}
	}
}

func TestChildEnv(t *testing.T) {
	env := childEnv([]string{"SERVER_PORT=8082", "TUNNEL=quick", "PATH=/bin", "ALLOWED_ORIGINS=x", "EXTRA=viejo"},
		Servicio{Nombre: "a", Env: map[string]string{"EXTRA": "nuevo"}}, 1234, "/d")
	got := strings.Join(env, ";")
	for _, want := range []string{"SERVER_PORT=1234", "TUNNEL=off", "PATH=/bin", "EXTRA=nuevo", "DATA_DIR=/d", "HOST=127.0.0.1"} {
		if !strings.Contains(got, want) {
			t.Errorf("falta %s en %s", want, got)
		}
	}
	for _, no := range []string{"SERVER_PORT=8082", "TUNNEL=quick", "ALLOWED_ORIGINS=x", "EXTRA=viejo"} {
		if strings.Contains(got, no) {
			t.Errorf("sobra %s en %s", no, got)
		}
	}
}

// fakeGitHub sirve /releases/latest y la descarga con SHA256SUMS de un binario.
func fakeGitHub(t *testing.T, repo, bin, tag string, data []byte) *httptest.Server {
	sum := sha256.Sum256(data)
	mux := http.NewServeMux()
	mux.HandleFunc("/"+repo+"/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/"+repo+"/releases/tag/"+tag, http.StatusFound)
	})
	mux.HandleFunc("/"+repo+"/releases/download/"+tag+"/SHA256SUMS", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "%s  %s\n", hex.EncodeToString(sum[:]), assetName(bin))
	})
	mux.HandleFunc("/"+repo+"/releases/download/"+tag+"/"+assetName(bin), func(w http.ResponseWriter, r *http.Request) { w.Write(data) })
	return httptest.NewServer(mux)
}

func buildFake(t *testing.T) []byte {
	out := filepath.Join(t.TempDir(), "fake")
	cmd := exec.Command("go", "build", "-o", out, "./testdata/fakeapp")
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux", "GOARCH="+runtime.GOARCH)
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, b)
	}
	b, _ := os.ReadFile(out)
	return b
}

func TestHubEndToEnd(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("solo Linux")
	}
	fake := buildFake(t)
	gh := fakeGitHub(t, "yo/app", "app", "v1.0.7", fake)
	defer gh.Close()
	githubBase = gh.URL

	wd, _ := os.Getwd()
	dir := t.TempDir()
	os.Chdir(dir)
	defer os.Chdir(wd)

	// latestTag y download.
	ctx := context.Background()
	if tag, err := latestTag(ctx, "yo/app"); err != nil || tag != "v1.0.7" {
		t.Fatalf("latestTag: %q %v", tag, err)
	}
	if err := download(ctx, "yo/app", "v1.0.7", "otro", filepath.Join(dir, "x")); err == nil {
		t.Fatal("debería fallar: binario que no está en SHA256SUMS")
	}

	cctx, cancel := context.WithCancel(ctx)
	h := &Hub{ctx: cctx, cancel: cancel, procs: map[string]*Proc{}, started: time.Now(), port: "0", restartSelf: make(chan struct{}, 1)}
	h.apply(Config{Servicios: []Servicio{{Nombre: "uno", Titulo: "Uno", Repo: "yo/app", Binario: "app", Env: map[string]string{"EXTRA": "hola", "PAGES_URL": "https://p/"}}}})
	srv := httptest.NewServer(h.handler())
	defer srv.Close()
	defer func() { cancel(); h.wg.Wait() }()

	var info ProcInfo
	for i := 0; i < 100; i++ {
		info = h.proc("uno").info()
		if info.Estado == "en marcha" {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if info.Estado != "en marcha" || info.Version != "v1.0.7" {
		t.Fatalf("estado: %+v", info)
	}

	get := func(path string) (int, map[string]string, http.Header) {
		cl := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		res, err := cl.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		m := map[string]string{}
		json.NewDecoder(res.Body).Decode(&m)
		return res.StatusCode, m, res.Header
	}
	code, m, _ := get("/uno/api/algo?x=1")
	if code != 200 || m["path"] != "/api/algo" || m["prefix"] != "/uno" || m["tunnel"] != "off" || m["extra"] != "hola" || m["pages"] != "https://p/" {
		t.Fatalf("proxy: %d %v", code, m)
	}
	if !strings.HasSuffix(m["data"], filepath.Join("apps", "uno", "data")) {
		t.Errorf("DATA_DIR: %s", m["data"])
	}
	if code, _, hd := get("/uno"); code != 301 || hd.Get("Location") != "/uno/" {
		t.Errorf("redirección a la barra: %d %s", code, hd.Get("Location"))
	}
	if code, _, hd := get("/uno/ir"); code != 302 || hd.Get("Location") != "/uno/destino" {
		t.Errorf("redirección relativa: %d %s", code, hd.Get("Location"))
	}
	if code, m, _ := get("/nada/"); code != 404 || m["error"] == "" {
		t.Errorf("servicio inexistente: %d %v", code, m)
	}
	res, _ := http.Get(srv.URL + "/")
	var st struct {
		Servicios []ProcInfo `json:"servicios"`
	}
	json.NewDecoder(res.Body).Decode(&st)
	res.Body.Close()
	if len(st.Servicios) != 1 || st.Servicios[0].Ruta != "/uno/" {
		t.Errorf("estado: %+v", st)
	}

	// Actualización en caliente: sale v1.0.8 y el servicio cambia sin que el servidor central se reinicie.
	gh2 := fakeGitHub(t, "yo/app", "app", "v1.0.8", fake)
	defer gh2.Close()
	githubBase = gh2.URL
	h.checkUpdates(ctx)
	for i := 0; i < 100; i++ {
		info = h.proc("uno").info()
		if info.Version == "v1.0.8" && info.Estado == "en marcha" {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if info.Version != "v1.0.8" || info.Estado != "en marcha" {
		t.Fatalf("tras actualizar: %+v", info)
	}
	if v, _ := os.ReadFile(filepath.Join("apps", "uno", "version.prev")); strings.TrimSpace(string(v)) != "v1.0.7" {
		t.Errorf("version.prev: %q", v)
	}
	if code, _, _ := get("/uno/x"); code != 200 {
		t.Errorf("tras actualizar responde %d", code)
	}

	// Se quita de la lista: se detiene y deja de atender.
	h.apply(Config{})
	if code, _, _ := get("/uno/x"); code != 404 {
		t.Errorf("servicio quitado responde %d", code)
	}
}

func TestTrustProxyYExited(t *testing.T) {
	env := strings.Join(childEnv([]string{"TRUST_PROXY=false"}, Servicio{Nombre: "a"}, 1, "/d"), ";")
	if !strings.Contains(env, "TRUST_PROXY=true") || strings.Contains(env, "TRUST_PROXY=false") {
		t.Errorf("TRUST_PROXY: %s", env)
	}
	cmd := exec.Command("sleep", "30")
	if err := cmd.Start(); err != nil {
		t.Skip(err)
	}
	pid := cmd.Process.Pid
	if exited(pid) {
		t.Fatal("recién lanzado no debería haber terminado")
	}
	cmd.Process.Kill()
	time.Sleep(200 * time.Millisecond)
	if !exited(pid) {
		t.Fatal("debería haber terminado")
	}
}

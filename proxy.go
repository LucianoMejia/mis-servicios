package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"time"
)

// handler reparte las peticiones: /<nombre>/… va a la app <nombre> (sin el prefijo),
// / muestra el estado y /salud responde si el servidor central está vivo.
func (h *Hub) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		if path == "/" || path == "/salud" {
			h.status(w, r)
			return
		}
		name, rest, _ := strings.Cut(strings.TrimPrefix(path, "/"), "/")
		p := h.proc(name)
		if p == nil {
			jsonError(w, http.StatusNotFound, "No existe ese servicio.")
			return
		}
		if !strings.HasPrefix(path, "/"+name+"/") { // /cuentas → /cuentas/
			u := *r.URL
			u.Path = "/" + name + "/"
			http.Redirect(w, r, u.String(), http.StatusMovedPermanently)
			return
		}
		port, ok := p.target()
		if !ok {
			w.Header().Set("Retry-After", "5")
			jsonError(w, http.StatusServiceUnavailable, "El servicio se está reiniciando. Intenta en unos segundos.")
			return
		}
		target := &url.URL{Scheme: "http", Host: fmt.Sprintf("127.0.0.1:%d", port)}
		prefix := "/" + name
		rp := &httputil.ReverseProxy{
			Rewrite: func(pr *httputil.ProxyRequest) {
				pr.SetURL(target)
				pr.Out.URL.Path = "/" + rest
				pr.Out.URL.RawPath = ""
				pr.Out.Host = pr.In.Host
				// Conserva la IP real que vino de Cloudflare.
				if xff := pr.In.Header.Get("X-Forwarded-For"); xff != "" {
					pr.Out.Header.Set("X-Forwarded-For", xff)
				}
				pr.SetXForwarded()
				pr.Out.Header.Set("X-Forwarded-Prefix", prefix)
			},
			FlushInterval: -1,
			ModifyResponse: func(res *http.Response) error {
				// Redirecciones relativas de la app («/algo») siguen dentro de su prefijo.
				if loc := res.Header.Get("Location"); strings.HasPrefix(loc, "/") && !strings.HasPrefix(loc, "//") {
					res.Header.Set("Location", prefix+loc)
				}
				return nil
			},
			ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
				jsonError(w, http.StatusBadGateway, "El servicio no respondió. Intenta de nuevo.")
			},
		}
		rp.ServeHTTP(w, r)
	})
}

func (h *Hub) status(w http.ResponseWriter, r *http.Request) {
	ps := h.list()
	infos := make([]ProcInfo, 0, len(ps))
	for _, p := range ps {
		infos = append(infos, p.info())
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(map[string]any{
		"ok":        true,
		"nombre":    "Mis servicios",
		"version":   version,
		"commit":    commit,
		"fecha":     buildDate,
		"desde":     h.started.Format(time.RFC3339),
		"servicios": infos,
	})
}

func jsonError(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

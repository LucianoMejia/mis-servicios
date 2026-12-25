package main

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"time"
)

// La lista de servicios vive en servicios.json, en el repositorio de GitHub.
// Para añadir un servicio basta con agregarlo ahí: el servidor la vuelve a leer cada pocos minutos.

//go:embed servicios.json
var defaultConfig []byte

type Servicio struct {
	Nombre  string            `json:"nombre"`  // también es la ruta: /cuentas
	Titulo  string            `json:"titulo"`  // nombre bonito para la consola
	Repo    string            `json:"repo"`    // dueño/repositorio de GitHub con Releases
	Binario string            `json:"binario"` // nombre del ejecutable en las Releases: <binario>-linux-<arch>
	Env     map[string]string `json:"env"`     // variables propias del servicio
	Apagado bool              `json:"apagado"` // true = no se arranca
}

type Config struct {
	Servicios []Servicio `json:"servicios"`
}

var (
	nombreRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,30}$`)
	repoRe   = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
	envKeyRe = regexp.MustCompile(`^[A-Z_][A-Z0-9_]*$`)
	// Variables que pone el servidor central y que un servicio no puede cambiar.
	reservadas = map[string]bool{"SERVER_PORT": true, "PORT": true, "HOST": true, "DATA_DIR": true, "TUNNEL": true}
)

func parseConfig(b []byte) (Config, error) {
	var c Config
	if err := json.Unmarshal(b, &c); err != nil {
		return c, fmt.Errorf("servicios.json no es JSON válido: %w", err)
	}
	seen := map[string]bool{}
	for _, s := range c.Servicios {
		switch {
		case !nombreRe.MatchString(s.Nombre):
			return c, fmt.Errorf("nombre de servicio inválido: %q (minúsculas, números y guiones)", s.Nombre)
		case s.Nombre == "salud" || s.Nombre == "api":
			return c, fmt.Errorf("el nombre %q está reservado", s.Nombre)
		case seen[s.Nombre]:
			return c, fmt.Errorf("servicio repetido: %q", s.Nombre)
		case !repoRe.MatchString(s.Repo):
			return c, fmt.Errorf("%s: repo inválido %q", s.Nombre, s.Repo)
		case !nombreRe.MatchString(s.Binario):
			return c, fmt.Errorf("%s: binario inválido %q", s.Nombre, s.Binario)
		}
		for k := range s.Env {
			if !envKeyRe.MatchString(k) || reservadas[k] {
				return c, fmt.Errorf("%s: variable no permitida %q", s.Nombre, k)
			}
		}
		seen[s.Nombre] = true
	}
	return c, nil
}

// loadLocalConfig usa la copia guardada (la última que se bajó) o, si no hay, la que viene dentro del ejecutable.
func loadLocalConfig() Config {
	if b, err := os.ReadFile(configFile); err == nil {
		if c, err := parseConfig(b); err == nil {
			return c
		} else {
			logf("servicios.json local: %v (se usa la lista incluida)", err)
		}
	}
	c, err := parseConfig(defaultConfig)
	if err != nil {
		panic(err)
	}
	return c
}

// fetchConfig baja servicios.json del repositorio. Devuelve los bytes para guardarlos si cambió.
func fetchConfig(url string) (Config, []byte, error) {
	cl := &http.Client{Timeout: 20 * time.Second}
	res, err := cl.Get(url + "?t=" + fmt.Sprint(time.Now().Unix()))
	if err != nil {
		return Config{}, nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return Config{}, nil, fmt.Errorf("servicios.json: %s", res.Status)
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return Config{}, nil, err
	}
	c, err := parseConfig(b)
	return c, b, err
}

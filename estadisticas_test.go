package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLeerStats(t *testing.T) {
	ahora := time.Now()
	hace := func(d time.Duration) int64 { return ahora.Add(-d).UnixMilli() }
	const dia = 24 * time.Hour
	escribir := func(path, s string) {
		t.Helper()
		os.MkdirAll(filepath.Dir(path), 0o755)
		if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	usuarios := fmt.Sprintf(`"users":[{"id":1,"creado":%d},{"id":2,"creado":%d},{"id":3,"creado":%d}]`, hace(time.Hour), hace(10*dia), hace(90*dia))

	// Mis pendientes: dos sesiones de la misma cuenta cuentan una vez.
	pend := t.TempDir()
	escribir(filepath.Join(pend, "core.json"), fmt.Sprintf(`{%s,"sessions":[{"user_id":1,"visto":%d},{"user_id":1,"visto":%d},{"user_id":2,"visto":%d},{"user_id":3,"visto":%d}]}`,
		usuarios, hace(time.Hour), hace(20*dia), hace(3*dia), hace(40*dia)))
	escribir(filepath.Join(pend, "tareas", "1.json"), `[{"hecha":true},{"hecha":false},{"hecha":true,"borrado":5}]`)
	escribir(filepath.Join(pend, "tareas", "2.json"), `[{"hecha":false}]`)
	s, err := leerStats(pend, ahora)
	if err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(s); got != "{3 1 2 1 2 [tareas: 3 (1 hechas)]}" {
		t.Errorf("pendientes: %s", got)
	}

	// Mi Pizarra usa otros nombres de campo.
	piz := t.TempDir()
	os.MkdirAll(filepath.Join(piz, "pizarras"), 0o755)
	escribir(filepath.Join(piz, "core.json"), fmt.Sprintf(`{%s,"sesiones":[{"uid":2,"visto":%d}],"pizarras":[{"enlace":"ver"},{"enlace":""},{"enlace":"ver","borrada":9}]}`, usuarios, hace(time.Hour)))
	s, err = leerStats(piz, ahora)
	if err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(s); got != "{3 1 2 1 1 [pizarras: 2 (1 compartidas)]}" {
		t.Errorf("pizarra: %s", got)
	}

	if _, err := leerStats(t.TempDir(), ahora); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("sin datos: %v", err)
	}
	escribir(filepath.Join(pend, "tareas", "2.json"), `{roto`)
	if _, err := leerStats(pend, ahora); err == nil || strings.Contains(err.Error(), "roto") {
		t.Errorf("archivo dañado: %v", err)
	}
}

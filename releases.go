package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"debug/elf"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"runtime"
	"strings"
	"time"
)

// Las apps publican sus ejecutables como Releases de GitHub (lo hace su workflow en cada push).
// El servidor central las revisa y, si hay una versión nueva, la baja, la verifica y la cambia en caliente,
// sin reiniciar el resto. Se usa github.com directamente (no la API), así no hay límite de consultas.

var githubBase = "https://github.com"

var noRedirect = &http.Client{
	Timeout:       20 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// latestTag devuelve la etiqueta de la última Release (por ejemplo "v1.0.21").
func latestTag(ctx context.Context, repo string) (string, error) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodHead, githubBase+"/"+repo+"/releases/latest", nil)
	res, err := noRedirect.Do(req)
	if err != nil {
		return "", err
	}
	res.Body.Close()
	loc := res.Header.Get("Location")
	if res.StatusCode < 300 || res.StatusCode >= 400 || !strings.Contains(loc, "/releases/tag/") {
		return "", fmt.Errorf("%s no tiene Releases (%s)", repo, res.Status)
	}
	tag := path.Base(loc)
	if tag == "" || tag == "." || strings.ContainsAny(tag, " /\\") {
		return "", fmt.Errorf("etiqueta rara en %s: %q", repo, loc)
	}
	return tag, nil
}

func assetName(bin string) string { return fmt.Sprintf("%s-linux-%s", bin, runtime.GOARCH) }

// download baja el ejecutable de una Release a dest, comprobando SHA256SUMS y que sea un ejecutable de Linux.
func download(ctx context.Context, repo, tag, bin, dest string) error {
	base := fmt.Sprintf("%s/%s/releases/download/%s/", githubBase, repo, tag)
	sums, err := fetch(ctx, base+"SHA256SUMS", 1<<20)
	if err != nil {
		return fmt.Errorf("SHA256SUMS: %w", err)
	}
	want := ""
	sc := bufio.NewScanner(strings.NewReader(string(sums)))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) == 2 && strings.TrimPrefix(f[1], "*") == assetName(bin) {
			want = strings.ToLower(f[0])
		}
	}
	if want == "" {
		return fmt.Errorf("%s no aparece en SHA256SUMS de %s", assetName(bin), tag)
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, base+assetName(bin), nil)
	res, err := (&http.Client{Timeout: 10 * time.Minute}).Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return fmt.Errorf("descarga de %s: %s", assetName(bin), res.Status)
	}
	tmp := dest + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(f, h), io.LimitReader(res.Body, 300<<20))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil && hex.EncodeToString(h.Sum(nil)) != want {
		err = errors.New("la suma SHA-256 no coincide")
	}
	if err == nil && !isELF(tmp) {
		err = errors.New("no es un ejecutable de Linux")
	}
	if err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dest)
}

func fetch(ctx context.Context, url string, max int64) ([]byte, error) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	res, err := (&http.Client{Timeout: time.Minute}).Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return nil, errors.New(res.Status)
	}
	return io.ReadAll(io.LimitReader(res.Body, max))
}

func isELF(p string) bool {
	f, err := elf.Open(p)
	if err != nil {
		return false
	}
	f.Close()
	return true
}

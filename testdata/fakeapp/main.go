// App de prueba: responde con su ruta y algunas variables.
package main

import (
	"encoding/json"
	"net/http"
	"os"
)

func main() {
	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ir" {
			http.Redirect(w, r, "/destino", http.StatusFound)
			return
		}
		json.NewEncoder(w).Encode(map[string]string{
			"path": r.URL.Path, "host": r.Host, "prefix": r.Header.Get("X-Forwarded-Prefix"),
			"data": os.Getenv("DATA_DIR"), "tunnel": os.Getenv("TUNNEL"), "extra": os.Getenv("EXTRA"), "pages": os.Getenv("PAGES_URL"),
		})
	})
	http.ListenAndServe(os.Getenv("HOST")+":"+os.Getenv("SERVER_PORT"), nil)
}

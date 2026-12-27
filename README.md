# Mis servicios

Un solo servidor del panel (Pterodactyl / Calagopus) que corre varias apps a la vez:
[Mis cuentas](https://github.com/LucianoMejia/mis-cuentas) y
[Mis pendientes](https://github.com/LucianoMejia/mis-pendientes), y las que se agreguen después.

- Cada app vive en `apps/<nombre>/` (su ejecutable, `.env` opcional y `data/`) y se publica en
  `https://<túnel>/<nombre>/`.
- Un solo túnel https gratis de Cloudflare para todas. Su dirección queda en `data/tunel.txt`;
  los workflows de GitHub Pages de cada app la leen y le agregan `/<nombre>`.
- Las apps se bajan y se actualizan solas desde sus **Releases de GitHub** (cada 2 minutos se revisa),
  una por una y sin reiniciar las demás. Si una versión nueva no arranca, vuelve sola a la anterior.
- El propio servidor central también se actualiza solo desde las Releases de este repositorio.

## Añadir una app

1. La app debe ser un ejecutable de Linux que escuche en `SERVER_PORT` y guarde sus datos en `DATA_DIR`,
   y su repositorio debe publicar Releases con `<binario>-linux-amd64` y `SHA256SUMS`
   (como los workflows de Mis cuentas y Mis pendientes).
2. Agrégala a [`servicios.json`](servicios.json):

   ```json
   { "nombre": "notas", "titulo": "Mis notas", "repo": "LucianoMejia/mis-notas", "binario": "mis-notas",
     "env": { "ALLOWED_ORIGINS": "https://lucianomejia.github.io" } }
   ```

3. Haz push. En menos de 5 minutos el servidor la baja y la arranca en `/notas/`.

Para apagar una sin borrarla, ponle `"apagado": true`. Sus datos se quedan en `apps/<nombre>/data/`.

## Variables que pone el servidor central

Cada app recibe `SERVER_PORT` (un puerto interno), `HOST=127.0.0.1`, `DATA_DIR=apps/<nombre>/data`,
`TUNNEL=off` y las de su `env`. Detrás del servidor central le llegan `X-Forwarded-For` (IP real) y
`X-Forwarded-Prefix` (`/<nombre>`).

## Consola del panel

`estado` · `estadisticas` · `tunel` · `reiniciar <app|todo>` · `actualizar` · `lista` · `detener`

`estadisticas` (o `stats`) muestra, por app, las cuentas registradas, las altas de los últimos 7 y 30 días,
las cuentas activas y cuánto contenido hay. Son solo totales y salen únicamente en la consola, nunca por el túnel.

## Panel

Servidor **Mis servicios** (`8ffedf22`, LuxuryNodes / Calagopus). Usa el egg «Mis cuentas», cuyo arranque es
`if [ -f mis-cuentas.new ]; then mv -f mis-cuentas.new mis-cuentas; fi; chmod +x mis-cuentas; ./mis-cuentas`,
así que **el ejecutable del servidor central está en la raíz con el nombre `mis-cuentas`** (la app Mis cuentas
de verdad está en `apps/cuentas/`). Se actualiza solo; no hace falta subir nada.

- No uses «Reinstall Server»: el instalador del egg compilaría la app Mis cuentas en la raíz en lugar del servidor central.
- Para cambiarlo a mano: descarga `servicios-linux-amd64` de la última Release y súbelo a la raíz como `mis-cuentas.new`, luego reinicia.

En `/` responde el estado en JSON (versiones y si cada app está en marcha).

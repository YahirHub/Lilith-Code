# 146. Autocompletado de la raíz `/skill`

## Problema

La paleta del chat mezclaba comandos slash y Agent Skills, pero el módulo `core.skills` registraba únicamente rutas dinámicas terminadas en dos puntos: `/skills:<nombre>` y el alias `/skill:<nombre>`.

Al escribir exactamente `/skill` o `/skills`, `Registry.MatchRoute` todavía no consideraba que el usuario estaba dentro de ese namespace. `buildPalette` terminaba buscando literalmente la cadena `skill` contra los nombres de las skills. Como las skills embebidas se llaman `frontend-development`, `ponytail-development`, `git-github`, etc., la búsqueda normalmente quedaba vacía. En cambio `/design` sí podía sugerir skills cuyo nombre coincidiera de forma fuzzy, ocultando la causa real.

## Cambio

- `internal/moduleapi.Registry.MatchRoute` reconoce también la raíz de una ruta dinámica eliminando únicamente su `:` final.
- La raíz sólo se considera route cuando no existe un slash command exacto con el mismo token; así `/demo` conserva precedencia si una distribución registra simultáneamente `/demo` y `/demo:*`.
- `/skill` y `/skills` ahora resuelven `core.skills` con target vacío. Para la paleta, `slashSearchQuery` convierte ese target vacío en búsqueda vacía y `buildPalette` muestra todas las skills habilitadas y `user-invocable`.
- `/skill:<texto>` y `/skills:<texto>` mantienen el filtrado existente por nombre.
- Ejecutar `/skill` directamente sin seleccionar una fila llega al handler de `core.skills` y muestra su mensaje de uso, en vez de caer como comando desconocido.

## Regresiones

Se añadieron pruebas para:

1. resolver `/skill` y `/skills` como raíz del route `core.skills`;
2. preservar precedencia de un comando exacto frente a una raíz dinámica homónima;
3. hacer que `slashSearchQuery` entregue consulta vacía para ambas raíces;
4. comprobar en la TUI que ambas raíces devuelven un catálogo no vacío compuesto sólo por filas `SlashItemSkill` e incluye skills embebidas conocidas.

## Validación

- `gofmt` aplicado a los Go modificados.
- `git diff --check` sin errores.
- `go test ./internal/moduleapi` pasa en una copia temporal adaptada al Go 1.23.2 disponible en este entorno. El `go.mod` real permanece en Go 1.25.12.
- Las pruebas dirigidas de `internal/tui` no pueden compilarse aquí porque varias dependencias externas no están en caché y el sandbox no tiene acceso a `proxy.golang.org`.

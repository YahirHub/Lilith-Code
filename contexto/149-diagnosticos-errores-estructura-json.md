# Fecha
2026-08-30

# Objetivo
Guardar evidencia técnica suficiente de errores de proveedor, tools, TUI y CLI para poder depurarlos sin persistir prompts, respuestas, credenciales ni valores de argumentos enviados a APIs.

# Decisiones tomadas
- Cada error terminal relevante genera un JSON independiente bajo `~/.li/errors/` (`%USERPROFILE%\\.li\\errors` en Windows).
- Los reportes sólo conservan metadatos seguros y estructura de JSON: claves, tipos, tamaños, longitudes, validez, balance y estado parcial.
- Nunca se guardan cuerpos HTTP, prompts, respuestas del modelo, API keys, tokens, headers sensibles ni valores de argumentos de tools.
- Los errores ya diagnosticados en una capa profunda se marcan para evitar duplicados genéricos al propagarse hacia TUI/CLI.
- Command Code añade una traza acotada de tipos de evento y tamaños, además de inspecciones separadas de argumentos streamed/finales.

# Arquitectura actual
`internal/logx` centraliza `ErrorReport`, saneamiento e inspección estructural de JSON. Providers y tools registran en la frontera donde existe el detalle útil; TUI y CLI sólo crean un reporte adicional cuando el error todavía no fue marcado como reportado. Los archivos usan nombres con timestamp UTC y permisos restrictivos cuando el sistema los soporta.

# Librerías usadas
Sólo librería estándar de Go y paquetes internos existentes. No se agregaron dependencias.

# Archivos importantes modificados
- `internal/logx/error_reports.go`
- `internal/logx/error_reports_test.go`
- `internal/providers/openai/diagnostics.go`
- `internal/providers/openai/client.go`
- `internal/providers/openai/commandcode_transport.go`
- `internal/tools/diagnostics.go`
- `internal/tools/diagnostics_test.go`
- `internal/tools/registry.go`
- `internal/tui/app.go`
- `internal/tui/chat.go`
- `internal/subagents/runtime.go`
- `cmd/li/main.go`
- `AGENTS.md`
- `install.md`
- `contexto/000-contexto-maestro.md`

# Problemas encontrados
- Un mensaje terminal como `argumentos JSON incompletos` no permitía saber si el corte ocurría en el modelo, gateway, stream, parser o ejecución local.
- Registrar payloads completos habría resuelto el diagnóstico a costa de exponer código, rutas, prompts o secretos.
- El mismo error podía atravesar varias capas y generar ruido duplicado.

# Soluciones implementadas
- Reportes JSON con estructura y tamaños, sin contenido privado.
- Inspección de JSON parcial para registrar claves alcanzadas, objetos/arrays abiertos, profundidad, strings abiertos y escapes pendientes.
- Traza Command Code con conteo por evento, eventos recientes y tamaño de inputs/deltas.
- Integración en provider, tools, TUI, subagentes y CLI.
- Marca interna de error ya reportado para deduplicar.
- Pruebas que buscan explícitamente secretos, prompts, rutas y cuerpos privados dentro del archivo de diagnóstico.

# Pendientes
- Definir política de retención/limpieza automática si el volumen real de `~/.li/errors/` llega a ser alto.
- Mantener los reportes acotados para que un stream muy largo no convierta el diagnóstico en otro problema de espacio.

# Próximos pasos
1. Reproducir errores reales y compartir únicamente el JSON de `~/.li/errors/` cuando se necesite soporte.
2. Si se añade metadata nueva, agregar antes una prueba que confirme que no serializa valores sensibles.

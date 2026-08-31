# Fecha
2026-08-30

# Objetivo
Corregir el caso en que Command Code mostraba correctamente una llamada grande de `write_file` durante el streaming, incluida su ruta, pero Lilith terminaba ejecutando la tool con argumentos vacíos o incompletos.

# Decisiones tomadas
- El fallo se corrige en el adaptador nativo de Command Code, no en `write_file` ni en la shell portátil.
- Los argumentos acumulados desde `tool-input-delta` se conservan como fuente válida hasta finalizar la llamada.
- `tool-input-end` se reconoce explícitamente y materializa el objeto streamed.
- El payload redundante de `tool-call` sólo sustituye/combina argumentos cuando aporta JSON utilizable; no puede borrar campos top-level ya recibidos.
- Un JSON de tool realmente truncado deja de degradarse silenciosamente a `{}` y produce un error de proveedor específico.
- `finish-step` y `finish` siguen siendo fronteras terminales aceptadas; no se depende de eventos posteriores para recuperar argumentos ya completos.

# Arquitectura actual
`internal/providers/openai/commandcode_transport.go` mantiene por llamada un estado separado para la tool y para sus argumentos streamed. Los eventos `tool-input-start`, `tool-input-delta`, `tool-input-end` y `tool-call` convergen en una reconciliación final antes de emitir `openai.ToolCall` al runtime. La TUI puede seguir mostrando el contenido parcial mientras el transporte conserva una copia estructural independiente para la ejecución final.

# Librerías usadas
Sólo librería estándar de Go y paquetes internos existentes. No se agregaron dependencias.

# Archivos importantes modificados
- `internal/providers/openai/commandcode_transport.go`
- `internal/providers/openai/commandcode_transport_test.go`
- `internal/tui/filepanel.go`
- `internal/tui/filepanel_test.go`

# Problemas encontrados
- Lilith podía acumular correctamente `path` y `content` durante `tool-input-delta`, pero el `tool-call` redundante final podía llegar vacío, parcial o con menos campos.
- El saneamiento anterior convertía JSON final inválido a `{}`, ocultando el origen del fallo y provocando mensajes engañosos como `empty path`.
- `tool-input-end` no se utilizaba como punto explícito de consolidación de la tool.

# Soluciones implementadas
- Conservación separada de argumentos streamed y finales.
- Reconciliación de objetos JSON top-level sin perder campos ya recibidos.
- Soporte explícito de `tool-input-end`.
- Rechazo claro de tools con JSON incompleto al cerrar el stream.
- Pruebas de regresión con rutas Windows y `write_file` grande.

# Pendientes
- Mantener vigilancia sobre cambios del protocolo no documentado `/alpha/generate` de Command Code.
- Si el proveedor cambia el orden o los nombres de eventos, actualizar la compatibilidad y sus pruebas antes de asumir que el parser local es culpable.

# Próximos pasos
1. Probar una escritura grande real con Command Code en Windows.
2. Si vuelve a truncarse, revisar el diagnóstico estructural de `~/.li/errors/` antes de tocar la semántica de archivos.

# Fecha
2026-08-30

# Objetivo
Resolver el truncado de tools grandes en Command Code sin imponer un techo artificial incorrecto y simplificar `write_file` para que su significado sea reemplazo completo del archivo cuando el modelo decide usar esa herramienta.

# Decisiones tomadas
- `/alpha/generate` requiere `params.max_tokens`; Lilith no puede omitir el campo.
- Lilith usa la capacidad de salida conocida del modelo cuando existe. Para `xiaomi/mimo-v2.5-pro` y `xiaomi/mimo-v2.5` se usan 131072 tokens de salida y contexto de 1M.
- El schema del gateway acepta como máximo 200000, pero algunas rutas upstream devuelven `Param Incorrect` cuando el valor supera la salida real del modelo; por eso no se fuerza 200000 globalmente.
- Para un modelo Command Code sin metadata de salida se usa 131072 como fallback y se reduce si la ventana de contexto conocida es menor.
- `write_file` significa reemplazo completo: crea si no existe y sobrescribe atómicamente si existe, sin `overwrite=true`.
- `expected_sha256` permanece como protección opcional de concurrencia cuando el caller necesita rechazar una escritura si el destino cambió desde una lectura previa.
- `create_file` conserva semántica estricta create-only. Las protecciones de overwrite de SSH/GitZip no cambian.

# Arquitectura actual
`internal/models/catalog.go` guarda metadata de contexto/salida por modelo. `providers.Enrich` completa esa metadata para catálogos live que sólo traen contexto. `buildCommandCodeEnvelope` calcula `params.max_tokens` mediante la capacidad efectiva del modelo y el contrato de Command Code. `write_file` usa el backend atómico existente: inspecciona el destino, aplica `expected_sha256` si fue suministrado y publica creación/reemplazo sin una segunda bandera de autorización.

# Librerías usadas
No se agregaron dependencias. Se reutilizan la librería estándar y los paquetes internos existentes.

# Archivos importantes modificados
- `internal/models/catalog.go`
- `internal/models/catalog_test.go`
- `internal/providers/catalog_test.go`
- `internal/providers/openai/commandcode_transport.go`
- `internal/providers/openai/commandcode_transport_test.go`
- `internal/tools/native_file_tools.go`
- `internal/tools/native_file_tools_test.go`
- `internal/tools/files.go`
- `internal/tools/registry.go`
- `internal/tui/chat.go`
- `internal/tui/chat_tools_test.go`
- `internal/tui/filepanel.go`
- `internal/tui/filepanel_test.go`
- `internal/tui/adaptive_guidance.go`
- `internal/tui/adaptive_guidance_test.go`
- `AGENTS.md`
- `install.md`
- `contexto/000-contexto-maestro.md`

# Problemas encontrados
- El diagnóstico real mostró miles de `tool-input-delta`, `tool-input-end` y `tool-call` válidos, pero el JSON terminó dentro del string `content`: era truncado de generación, no pérdida de la ruta ni fallo de `go-portable-shell`.
- Un fallback antiguo de 16384 tokens podía cortar `write_file` grandes.
- Intentar eliminar el límite enviando un valor enorme falló porque Command Code valida `max_tokens`; 200000 pasa el schema general pero MiMo rechaza valores superiores a su salida real con `Param Incorrect`.
- La política `OVERWRITE_REQUIRED` obligaba al modelo a repetir una generación completa aunque hubiera elegido deliberadamente `write_file` para regenerar un archivo.

# Soluciones implementadas
- MiMo V2.5 Pro/V2.5 queda enriquecido a contexto 1M y salida 131072.
- Command Code envía el límite real conocido por modelo y un fallback razonable para modelos sin metadata.
- El diagnóstico guarda `requested_max_tokens` y `finish_reason` sin contenido privado; si el proveedor termina por `length` con una tool incompleta, el mensaje explica que se alcanzó el límite del modelo/proveedor.
- Se eliminó `overwrite` del schema de `write_file` y el runtime reemplaza directamente destinos existentes de forma atómica.
- La TUI ya no corta el stream de `write_file` por existencia del destino ni produce `OVERWRITE_REQUIRED`.
- Se añadieron regresiones para `max_tokens`, reemplazo, `expected_sha256` y streaming hacia archivos existentes.

# Pendientes
- El endpoint `/alpha/generate` es no documentado y puede cambiar; conservar pruebas de contrato y diagnóstico estructural.
- Para modelos nuevos de Command Code, incorporar su metadata real de salida cuando esté disponible en una fuente confiable en vez de ampliar el fallback a ciegas.

# Próximos pasos
1. Validar en Windows una regeneración real de archivo grande con `xiaomi/mimo-v2.5-pro`.
2. Confirmar en `~/.li/errors/` que cualquier fallo futuro informa `requested_max_tokens`/`finish_reason` sin exponer contenido.
3. Si aparece otro `Param Incorrect`, comparar primero el envelope y la metadata del modelo con el protocolo vigente antes de cambiar límites globales.

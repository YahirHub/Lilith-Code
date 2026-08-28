# 147. Guidance adaptativo por comportamiento del modelo

## Problema

Los modelos pequeños o gratuitos pueden entender correctamente la tarea general pero degradarse en la frontera de herramientas: emitir argumentos incompletos, insistir con `create_file` sobre un archivo existente, inventar aliases o sustituir las herramientas nativas de archivos por `cat`, heredocs, `echo`, `printf` o redirecciones de PowerShell.

Endurecer permanentemente el system prompt para compensarlos perjudicaría a los modelos que ya usan las herramientas correctamente: añade tokens, rigidez y ruido al prefijo cacheable aunque nunca lo necesiten. Tampoco es correcto decidir que un modelo es "débil" por su nombre, proveedor o precio.

## Diseño

Lilith incorpora guidance adaptativo **por comportamiento observado**, no por identidad o heurística de modelo:

- cada combinación `provider + model` empieza en nivel cero y no recibe ningún bloque adicional;
- una llamada correcta no crea siquiera estado adaptativo para ese modelo;
- el estado vive sólo en la conversación activa, no se persiste en la sesión y se limpia con `Clear`/`/clear` o al cargar otra sesión;
- cambiar de modelo o proveedor no arrastra reglas activadas por otro. Si se vuelve al mismo `provider + model` dentro de la conversación, se recupera únicamente su propio estado temporal;
- el system prompt cacheable permanece byte-for-byte igual. El guidance se agrega cerca del turno actual, dentro de `<lilith_runtime_state>`, como `<adaptive_model_guidance>`;
- errores normales de ingeniería (por ejemplo un compilador que falla) son neutrales: ni activan ni reducen guidance.

## Categorías observadas

El runtime mantiene niveles independientes y acotados para:

1. **Argumentos malformados**: JSON inválido, `path` vacío/placeholder o `command` vacío.
2. **Workflow de archivos**: `FILE_EXISTS`, `OVERWRITE_REQUIRED`, `USE_CREATE_FILE`, `WRITE_BLOCKED` y payloads completos demasiado grandes.
3. **Escritura de archivos mediante shell**: generación con `cat`/`echo`/`printf`/`tee` más redirección/heredoc, o `Set-Content`, `Add-Content`, `Out-File`, `WriteAllText`/`AppendAllText`. Esta categoría se detecta por los argumentos de la tool incluso si el comando termina con exit code 0.
4. **Selección de tools**: nombres desconocidos o tools no disponibles.
5. **Secuencial temporal**: si se repite el mismo tipo de fallo, se añade la regla de hacer una operación de herramienta por vez y esperar su resultado antes de decidir la siguiente.

La detección de shell es deliberadamente específica: una redirección genérica de salida no activa guidance por sí sola, para no penalizar casos legítimos como producir un patch desde una herramienta de línea de comandos.

## Escalado y recuperación

Cada categoría tiene dos niveles útiles. El primer fallo añade sólo la regla relacionada con ese fallo. Repetir la misma clase de error eleva el nivel y activa temporalmente el comportamiento secuencial.

Después de **tres operaciones de herramienta correctas consecutivas**, todos los niveles activos bajan un escalón. Esto evita retirar la ayuda por una única llamada afortunada, pero permite que el modelo vuelva gradualmente al comportamiento normal. Cuando todos los niveles llegan a cero, `<adaptive_model_guidance>` desaparece por completo.

Ejemplos de reglas que sólo aparecen cuando corresponden:

- volver a emitir la misma tool con `path`/`command` completos en vez de cambiar de estrategia;
- interpretar `FILE_EXISTS`/`OVERWRITE_REQUIRED` como redirects y no como permiso para borrar el archivo;
- usar `read_files` + `str_replace`/`apply_diff` sobre archivos existentes y `write_file`/`append_file` para contenido completo;
- no generar archivos mediante heredocs/redirección de terminal;
- usar sólo tools presentes en schemas y `tool_search` si no se conoce una capacidad;
- una tool por vez mientras persistan fallos repetidos.

## Concurrencia

`runTools` sigue ejecutándose fuera del goroutine de estado de la TUI. Para no introducir carreras, `toolResultsMsg` transporta también una copia de las `ToolCall` originales. El análisis de resultado + argumentos y la mutación de `guidanceByModel` se realizan únicamente al procesar `toolResultsMsg` dentro de `ChatModel.Update`.

El preflight de escritura que corta un stream (`FILE_EXISTS`, etc.) ya vuelve al goroutine de estado, por lo que observa el fallo allí antes de iniciar la siguiente petición al proveedor.

## Regresiones

Se añadieron pruebas para asegurar que:

- un modelo limpio no recibe `<adaptive_model_guidance>` y no crea estado interno;
- activar guidance no modifica el system prompt cacheable;
- el bloque se adjunta sólo al runtime state del turno actual;
- el estado está aislado por provider y modelo;
- dos fallos iguales escalan a JSON completo + una tool por vez;
- seis operaciones correctas eliminan gradualmente una escalada de nivel 2;
- errores ordinarios de compilación no activan guidance;
- un heredoc/redirección usado para generar archivos activa guidance aunque el comando tenga éxito;
- `go test ./...` y otros usos normales de terminal no activan reglas adicionales.

## Validación disponible en este entorno

- `gofmt` aplicado a los archivos Go modificados.
- `git diff --check` sin errores.
- El núcleo de `adaptive_guidance.go` compila y pasa una suite aislada con stubs usando el Go 1.23.2 disponible.
- La suite real de `internal/tui` no puede compilarse en este sandbox porque el repositorio exige Go 1.25.12 y faltan módulos externos en caché; la red a `proxy.golang.org` está bloqueada. El `go.mod` real permanece en Go 1.25.12.

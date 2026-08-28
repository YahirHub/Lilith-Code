# 145. Provider nativo Command Code

## Objetivo

Command Code deja de ser sólo una familia de modelos conocida por `internal/models` y pasa a ser un provider de primera clase dentro de Lilith. La integración toma como referencia el módulo `opencode-commandcode-provider` aportado para esta tarea y conserva su protocolo nativo; no se registra como un endpoint OpenAI-compatible.

## Protocolo de generación

El provider integrado usa:

- `POST https://api.commandcode.ai/alpha/generate`;
- `Authorization: Bearer <credencial>`;
- `x-command-code-version` compatible con el CLI actual;
- `x-cli-environment: production`;
- `x-project-slug` derivado del nombre del workspace actual.

El cuerpo conserva el envelope esperado por Command Code (`config`, `memory`, `taste`, `skills`, `permissionMode`, `params`, `threadId`). Cada request obtiene un `threadId` independiente. `params.reasoning_effort` se propaga cuando una skill/subagente fija esfuerzo explícito.

Los mensajes system se concatenan en `params.system`; user, assistant y tool se convierten al formato nativo. Las llamadas de herramienta conservan `toolCallId`, nombre e input JSON y los resultados se devuelven como `tool-result`.

Las definiciones OpenAI-style que ya produce Lilith se adaptan a `type=function`, `name`, `description` e `input_schema`. Por ello chat principal, skills y subagentes siguen usando el mismo contrato interno de tools sin necesitar una implementación paralela.

## Streaming y reasoning

`internal/providers/openai/commandcode_transport.go` actúa como adaptador entre el contrato interno `Request/Chunk` y el stream SSE/JSONL de Command Code. Reconoce:

- `text-delta`;
- `reasoning-delta` / `reasoning-end`;
- `tool-input-start` / `tool-input-delta` del protocolo observado en el módulo aportado;
- `tool-call`;
- `finish` actual y `finish-step` legacy;
- `error`.

Los argumentos de tools se muestran de forma parcial mientras llegan y se emiten saneados al finalizar. Un `finish` o `finish-step` marca frontera terminal; un EOF anterior se considera respuesta truncada y conserva las reglas de recuperación de transporte existentes de Lilith.

No se copió el timeout total de cinco minutos del módulo de referencia. Command Code hereda los watchdogs de inactividad y la recuperación de red de Lilith, de modo que una generación larga pero activa no se cancela artificialmente.

## Versión de compatibilidad

El módulo de referencia llevaba una versión fija de CLI. Lilith no debe depender indefinidamente de una versión embebida obsoleta porque el endpoint nativo valida `x-command-code-version`.

La integración:

1. permite override explícito mediante `LILITH_COMMANDCODE_VERSION`;
2. consulta de forma acotada y cacheada la versión `latest` del paquete `command-code`;
3. conserva un fallback conocido si no hay red;
4. ante `403 upgrade_required`, fuerza una actualización y reintenta una sola vez.

La consulta de metadata tiene timeout corto y su fallback también queda cacheado, por lo que trabajar offline no añade una espera de red en cada request.

## Credenciales

La resolución respeta esta prioridad:

1. API key guardada por Lilith en `provider-auth.json`;
2. `COMMANDCODE_API_KEY`;
3. `~/.commandcode/auth.json`;
4. `~/.pi/agent/auth.json`.

Se aceptan las formas observadas en el provider de referencia: `apiKey`, `commandcode` como string y `commandcode: {type:"oauth", access:"..."}`. Los archivos externos sólo se leen; Lilith no los modifica ni copia su contenido a su propio store salvo que el usuario pegue una key explícitamente en `/login`.

## Registro, onboarding y catálogo

Command Code se registra como provider built-in con:

- ID `commandcode`;
- transport `commandcode`;
- auth `api_key` con descubrimiento externo adicional;
- catálogo `commandcode`;
- `Bundled=true` en el sentido de conector integrado, no de acceso gratuito.

`/login` incorpora una tarjeta **Command Code** y una pantalla propia para pegar una API key o reutilizar una sesión/variable ya existente. `/providers` lo muestra como provider nativo y `/models` sólo expone sus modelos cuando la credencial puede resolverse.

La generación no usa `/chat/completions` y el catálogo no usa el `/models` OpenAI genérico. Un provider conectado consulta el catálogo público `GET /provider/v1/models` sin reenviar la API key; la respuesta live se enriquece con `internal/models` cuando faltan límites y se guarda en `provider-model-cache.json`, de modo que modelos publicados después de compilar Lilith sobreviven reinicios y cortes de red.

Antes del primer refresco existe un fallback offline de 50 IDs ya consolidados en `120-go-sum-y-catalogo-commandcode.md`. El `models.json` del módulo aportado es anterior y no se usa como fuente autoritativa porque contiene metadata que ya fue superada en Lilith.

## Arquitectura

Se añadió `internal/providers/commandcode/` para mantener aisladas las piezas específicas del provider (fallback de modelos, credenciales y versión de protocolo). El cliente compartido conserva `internal/providers/openai` como contrato interno, pero selecciona el transport por `Provider.Transport`. Un provider custom persistido sin transport continúa usando OpenAI-compatible por compatibilidad.

`Provider.Catalog` distingue el catálogo OpenAI-style `remote` del catálogo `commandcode`. Esto permite declarar la ruta `/provider/v1/models` sin hardcodear la decisión en la TUI ni fingir que Command Code expone un `/models` OpenAI genérico.

Los IDs de todos los providers built-in quedan reservados en `Upsert`; un custom ya no puede apropiarse de `commandcode`, `openai-codex` u `opencode-free`.

## Pruebas

Se añadieron regresiones para:

- resolución de las tres formas de archivo de autenticación y prioridad de credenciales;
- registro built-in, transport nativo, catálogo Command Code y fallback de 50 modelos;
- conexión mediante `COMMANDCODE_API_KEY`;
- refresco mediante `/provider/v1/models`, incluida autenticación y `context_length` de modelos desconocidos;
- envelope, headers, `threadId`, system prompt, max output, `reasoning_effort`, tools y tool calls del transport;
- `finish` actual, compatibilidad con `finish-step` y rechazo de streams truncados sin evento terminal;
- presencia de Command Code como cuarta ruta del onboarding.

En el entorno de esta tarea, `go test ./internal/providers/commandcode`, las regresiones Command Code de `internal/providers/openai` y las de `internal/providers` compilaron y pasaron usando temporalmente Go 1.23.2 sólo para esos paquetes, restaurando inmediatamente `go.mod` a su requisito real Go 1.25.12. La suite TUI completa no puede resolverse aquí porque sus módulos externos no están cacheados y el sandbox no tiene red; esa limitación no se oculta como prueba exitosa.

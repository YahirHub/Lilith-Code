# 143. Corregir la geometría del primer frame de tview

## Síntoma

En Windows, Lilith podía abrir con el chat visualmente comprimido o cortado como si
la terminal midiera aproximadamente `80x20`. Al redimensionar la ventana, incluso un
solo píxel, la interfaz se recomponía y ocupaba correctamente todo el terminal.

## Causa

`ChatModel` conserva `80x20` como geometría provisional mientras todavía no existe
un `WindowSizeMsg`. El runtime tview construía el primer `View()` inmediatamente
después de crear la aplicación, antes de propagar al `RootModel` el tamaño físico de
la pantalla.

En Windows, `runner_windows.go` crea e inicializa explícitamente el `tcell.Screen`
antes de entrar a `runRootTView`, por lo que `screen.Size()` ya contiene la geometría
real. Sin embargo esa información sólo llegaba al modelo más tarde, mediante el
primer `Draw`/`EventResize`. El primer frame, por tanto, podía pintarse con el fallback
provisional y quedaba dependiendo de un redraw posterior.

## Corrección

`runRootTView` ahora, cuando recibe una pantalla Tcell ya inicializada:

1. consulta `screen.Size()`;
2. entrega sincrónicamente un `uikit.WindowSizeMsg` al `RootModel`;
3. conserva cualquier comando secundario generado por ese resize;
4. sólo entonces construye el primer `View()` y arranca los loops de modelo/render.

Los cambios posteriores de tamaño siguen usando las rutas normales de Tcell/tview.
No se añadió ningún `sleep`, redraw artificial ni heurística de ancho.

La sustitución del `RootModel` después de `Update` quedó además centralizada en
`replaceRoot`, de modo que el resize inicial y el loop normal usan exactamente la
misma semántica.

## Prueba de regresión

Se añadió `TestTViewRuntimeSeedsKnownScreenSizeBeforeFirstView`, que simula una
pantalla inicializada de `137x41` y comprueba que:

- `AppContext` recibe `137x41`;
- la pantalla lógica recibe el `WindowSizeMsg`;
- el primer `RootModel.View()` ya observa `137x41`, sin pasar por una geometría
  provisional.

## Validación

Se ejecutan `gofmt` y `git diff --check`. La suite Go oficial requiere el toolchain
y las dependencias declaradas por el proyecto; si el entorno de entrega no puede
obtener Go 1.25.12, la validación completa debe repetirse en el entorno Windows del
proyecto con `scripts/test.cmd`.

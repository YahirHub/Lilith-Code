# 144. Sincronizar físicamente Tcell después de cambios de geometría

## Síntoma confirmado

En Windows Terminal, Lilith podía arrancar mostrando dos estados físicos superpuestos:

- la frase de bienvenida aparecía una vez correctamente y otra como una fila comprimida;
- quedaban dos bordes del editor en posiciones verticales distintas;
- el status inferior podía conservar caracteres del frame anterior;
- al redimensionar la ventana incluso mínimamente, el terminal se recomponía de inmediato.

La captura posterior al resize demostraba que el estado lógico del chat era correcto. El problema restante no era únicamente el ancho/alto inicial documentado en `143`, sino celdas físicas obsoletas que Tcell no volvía a emitir porque su buffer incremental ya las consideraba actualizadas.

## Antecedente

El backend Tcell de Windows anterior a la migración completa a tview (`075-runtime-dual-tcell-windows.md`) ya trataba explícitamente esta clase de artefactos. Aquel renderer hacía `Sync()` en:

- el primer frame;
- cambios de tamaño;
- paste;
- Enter;
- contracciones verticales.

Al migrar el render físico a `tview.TextView`, `tview.Application` pasó a ejecutar `Clear()+Show()` por frame y se perdió la marca `forceSync` que sobrevivía a la cola latest-only. En Windows VT, `Show()` puede no ser suficiente para borrar físicamente filas que quedaron de una geometría anterior. Tcell recomienda `Sync()` al procesar resizes porque invalida su caché física y vuelve a emitir la pantalla completa.

## Corrección

El runtime tview recupera una sincronización física selectiva sin abandonar tview ni bloquear el loop de estado:

1. `tviewFrame` incorpora `forceSync`.
2. `modelLoop` marca el siguiente frame cuando procesa `WindowSizeMsg`, paste o Enter.
3. La cola latest-only combina `forceSync` con OR al reemplazar un frame pendiente, por lo que un frame de streaming más nuevo no puede borrar la necesidad de resincronizar.
4. `renderLoop` mantiene `QueueUpdateDraw` como único camino de pintura normal. Sólo después de que ese frame correcto ya fue dibujado solicita `Application.Sync()`, que ejecuta `Tcell.Sync()` dentro del event loop de tview.

Esto es importante en el arranque: el primer `Draw` de la superficie emite la geometría física observada; el modelo genera el frame con esa geometría y ese frame termina en un `Sync()` completo. Por tanto, aunque Windows haya conservado celdas del frame de reconciliación inicial, desaparecen sin exigir que el usuario redimensione la ventana.

## Alcance

No se añadió `sleep`, polling ni un segundo renderer. `tview.Application` continúa siendo el único propietario de la terminal y el loop de streaming sigue desacoplado del render físico. La sincronización completa ocurre únicamente en límites de geometría/editor poco frecuentes.

La regla se aplica también en otros sistemas operativos. Es inocua en terminales donde `Show()` ya era suficiente y coincide con la recomendación de Tcell de usar `Sync()` tras un resize.

## Pruebas de regresión

- `TestTViewFrameQueuePreservesFullSyncWhenCoalescing` comprueba que una solicitud de resincronización no se pierde cuando un frame más nuevo reemplaza al pendiente.
- `TestTViewFrameNeedsSyncForGeometryAndEditorTransitions` fija los límites que requieren sync: resize, paste y Enter; una tecla ordinaria o un mensaje de runtime no la solicitan.
- Se mantiene `TestTViewRuntimeSeedsKnownScreenSizeBeforeFirstView` de `143`, porque geometría lógica correcta y sincronización física son dos invariantes complementarios.

## Validación manual recomendada

En Windows Terminal:

1. abrir Lilith varias veces con la terminal maximizada y restaurada;
2. comprobar que desde el primer frame sólo existe una frase de bienvenida y un borde de input;
3. no redimensionar la ventana para provocar la corrección;
4. pegar texto multilínea y enviarlo con Enter, verificando que al contraerse el editor no quedan filas fantasma;
5. redimensionar durante streaming y comprobar que no aparecen residuos.

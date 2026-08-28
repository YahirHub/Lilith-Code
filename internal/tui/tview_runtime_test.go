package tui

import (
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/lilith/li/internal/tui/uikit"
	"github.com/rivo/tview"
)

func TestTViewSurfacePasteIsAtomic(t *testing.T) {
	messages := make(chan uikit.Msg, 1)
	surface := newTViewModelSurface(func(msg uikit.Msg) { messages <- msg })

	surface.PasteHandler()("primera\r\nsegunda\rtercera", nil)

	select {
	case raw := <-messages:
		msg, ok := raw.(uikit.KeyMsg)
		if !ok {
			t.Fatalf("se esperaba uikit.KeyMsg, se obtuvo %T", raw)
		}
		if !msg.Paste {
			t.Fatal("el bloque debe conservar Paste=true")
		}
		if got, want := string(msg.Runes), "primera\nsegunda\ntercera"; got != want {
			t.Fatalf("pegado normalizado inesperado: got %q want %q", got, want)
		}
	case <-time.After(time.Second):
		t.Fatal("el PasteHandler no publicó el bloque")
	}
}

func TestTViewSurfacePreservesSpaceRune(t *testing.T) {
	messages := make(chan uikit.Msg, 1)
	surface := newTViewModelSurface(func(msg uikit.Msg) { messages <- msg })

	surface.InputHandler()(tcell.NewEventKey(tcell.KeyRune, ' ', tcell.ModNone), nil)

	select {
	case raw := <-messages:
		msg, ok := raw.(uikit.KeyMsg)
		if !ok {
			t.Fatalf("se esperaba uikit.KeyMsg, se obtuvo %T", raw)
		}
		if msg.Type != uikit.KeySpace || string(msg.Runes) != " " {
			t.Fatalf("espacio inválido: type=%v runes=%q", msg.Type, string(msg.Runes))
		}
	case <-time.After(time.Second):
		t.Fatal("el InputHandler no publicó el espacio")
	}
}

func TestTViewSurfaceFirstDrawReportsPhysicalGeometry(t *testing.T) {
	messages := make(chan uikit.Msg, 1)
	surface := newTViewModelSurface(func(msg uikit.Msg) { messages <- msg })
	surface.SetRect(0, 0, 137, 41)
	surface.setView("frame")

	screen := tcell.NewSimulationScreen("UTF-8")
	if err := screen.Init(); err != nil {
		t.Fatalf("inicializar pantalla simulada: %v", err)
	}
	defer screen.Fini()
	screen.SetSize(137, 41)

	surface.Draw(screen)

	select {
	case raw := <-messages:
		size, ok := raw.(uikit.WindowSizeMsg)
		if !ok {
			t.Fatalf("se esperaba WindowSizeMsg, se obtuvo %T", raw)
		}
		if size.Width != 137 || size.Height != 41 {
			t.Fatalf("geometría física inesperada: got=%dx%d want=137x41", size.Width, size.Height)
		}
	case <-time.After(time.Second):
		t.Fatal("el primer Draw no publicó la geometría física")
	}
}

func TestTViewSurfaceAcceptsLargeMultilinePaste(t *testing.T) {
	messages := make(chan uikit.Msg, 1)
	surface := newTViewModelSurface(func(msg uikit.Msg) { messages <- msg })
	lines := make([]string, 64)
	for index := range lines {
		lines[index] = strings.Repeat(string(rune('a'+index%26)), 96)
	}
	pasted := strings.Join(lines, "\r\n")

	surface.PasteHandler()(pasted, nil)

	select {
	case raw := <-messages:
		msg := raw.(uikit.KeyMsg)
		got := string(msg.Runes)
		if strings.Count(got, "\n") != len(lines)-1 {
			t.Fatalf("líneas perdidas: got=%d want=%d", strings.Count(got, "\n")+1, len(lines))
		}
		if len([]rune(got)) <= 5000 {
			t.Fatalf("la prueba debe superar 5000 runes, obtuvo %d", len([]rune(got)))
		}
		if !strings.HasSuffix(got, lines[len(lines)-1]) {
			t.Fatal("el final del bloque pegado fue truncado")
		}
	case <-time.After(time.Second):
		t.Fatal("el PasteHandler no publicó el bloque largo")
	}
}

func TestTViewMouseDoesNotDuplicateSyntheticClicks(t *testing.T) {
	event := tcell.NewEventMouse(4, 7, tcell.Button1, tcell.ModNone)
	if _, ok := tviewMouseMsg(tview.MouseLeftClick, event); ok {
		t.Fatal("el click sintético debe ignorarse para no duplicar press/release")
	}

	msg, ok := tviewMouseMsg(tview.MouseLeftDown, event)
	if !ok {
		t.Fatal("MouseLeftDown debe traducirse")
	}
	mouse := uikit.MouseEvent(msg)
	if mouse.X != 4 || mouse.Y != 7 || mouse.Action != uikit.MouseActionPress || mouse.Button != uikit.MouseButtonLeft {
		t.Fatalf("traducción de ratón inesperada: %+v", mouse)
	}
}

func TestTViewRuntimeDispatchesBatchCommands(t *testing.T) {
	runtime := &tviewRuntime{
		messages: newTViewMessageQueue(),
		stopped:  make(chan struct{}),
	}
	runtime.dispatch(uikit.Batch(
		func() uikit.Msg { return systemMsg{text: "uno"} },
		func() uikit.Msg { return systemMsg{text: "dos"} },
	))

	seen := map[string]bool{}
	for len(seen) < 2 {
		timedOut := make(chan struct{})
		go func() {
			time.Sleep(time.Second)
			close(timedOut)
		}()
		raw, ok := runtime.messages.pop(timedOut)
		if !ok {
			t.Fatalf("batch incompleto: %+v", seen)
		}
		msg, ok := raw.(systemMsg)
		if !ok {
			t.Fatalf("mensaje inesperado: %T", raw)
		}
		seen[msg.text] = true
	}
}

func TestForwardTViewCtrlCClonesEvent(t *testing.T) {
	original := tcell.NewEventKey(tcell.KeyCtrlC, 0, tcell.ModCtrl)
	forwarded := forwardTViewCtrlC(original)
	if forwarded == original {
		t.Fatal("Ctrl+C debe clonarse para evitar el cierre automático de tview")
	}
	if forwarded.Key() != tcell.KeyCtrlC || forwarded.Modifiers() != tcell.ModCtrl {
		t.Fatalf("Ctrl+C clonado inesperado: key=%v modifiers=%v", forwarded.Key(), forwarded.Modifiers())
	}

	regular := tcell.NewEventKey(tcell.KeyRune, 'x', tcell.ModNone)
	if got := forwardTViewCtrlC(regular); got != regular {
		t.Fatal("las teclas normales deben conservar el evento original")
	}
}

func TestTViewMessageQueueIsNonBlockingAndOrdered(t *testing.T) {
	queue := newTViewMessageQueue()
	const total = 10000

	done := make(chan struct{})
	go func() {
		for index := 0; index < total; index++ {
			queue.push(systemMsg{text: fmt.Sprintf("%05d", index)})
		}
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("la cola bloqueó al productor")
	}

	stopped := make(chan struct{})
	defer close(stopped)
	for index := 0; index < total; index++ {
		raw, ok := queue.pop(stopped)
		if !ok {
			t.Fatalf("la cola terminó en %d", index)
		}
		msg, ok := raw.(systemMsg)
		if !ok {
			t.Fatalf("mensaje inesperado: %T", raw)
		}
		if want := fmt.Sprintf("%05d", index); msg.text != want {
			t.Fatalf("orden alterado en %d: got=%q want=%q", index, msg.text, want)
		}
	}
}

func TestTranslateViewForTViewEscapesLiteralStyleTags(t *testing.T) {
	got := translateViewForTView("usuario: [red] no es un color")
	if strings.Contains(got, "[red]") {
		t.Fatalf("un tag literal de usuario llegó activo a TextView: %q", got)
	}
	if !strings.Contains(got, "[red[]") {
		t.Fatalf("el tag literal no quedó escapado para tview: %q", got)
	}
}

func TestTViewFrameQueueKeepsOnlyLatestFrameWithoutBlocking(t *testing.T) {
	queue := newTViewFrameQueue()
	const total = 10000

	done := make(chan struct{})
	go func() {
		for index := 0; index < total; index++ {
			queue.publish(tviewFrame{view: fmt.Sprintf("frame-%05d", index)})
		}
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("publicar frames quedó bloqueado por un consumidor lento")
	}

	stopped := make(chan struct{})
	defer close(stopped)
	frame, ok := queue.pop(stopped)
	if !ok {
		t.Fatal("la cola terminó antes de entregar el frame")
	}
	if want := fmt.Sprintf("frame-%05d", total-1); frame.view != want {
		t.Fatalf("se conservó un frame obsoleto: got=%q want=%q", frame.view, want)
	}
}

func TestTViewFrameQueuePreservesFullSyncWhenCoalescing(t *testing.T) {
	queue := newTViewFrameQueue()
	queue.publish(tviewFrame{view: "resize", forceSync: true})
	queue.publish(tviewFrame{view: "latest"})

	stopped := make(chan struct{})
	defer close(stopped)
	frame, ok := queue.pop(stopped)
	if !ok {
		t.Fatal("la cola terminó antes de entregar el frame")
	}
	if frame.view != "latest" {
		t.Fatalf("no se conservó el frame más reciente: got=%q", frame.view)
	}
	if !frame.forceSync {
		t.Fatal("el redraw físico pendiente se perdió al coalescer frames")
	}
}

func TestTViewFrameNeedsSyncForGeometryAndEditorTransitions(t *testing.T) {
	tests := []struct {
		name string
		msg  uikit.Msg
		want bool
	}{
		{name: "resize", msg: uikit.WindowSizeMsg{Width: 120, Height: 40}, want: true},
		{name: "paste", msg: uikit.KeyMsg{Type: uikit.KeyRunes, Runes: []rune("dos\nlíneas"), Paste: true}, want: true},
		{name: "enter", msg: uikit.KeyMsg{Type: uikit.KeyEnter}, want: true},
		{name: "rune", msg: uikit.KeyMsg{Type: uikit.KeyRunes, Runes: []rune("x")}, want: false},
		{name: "runtime", msg: runtimeThroughputMsg{}, want: false},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := tviewFrameNeedsSync(test.msg); got != test.want {
				t.Fatalf("sync inesperado: got=%v want=%v", got, test.want)
			}
		})
	}
}

type runtimeThroughputMsg struct{}

type runtimeInitialSizeModel struct {
	width  int
	height int
}

func (m *runtimeInitialSizeModel) Init() uikit.Cmd { return nil }

func (m *runtimeInitialSizeModel) Update(msg uikit.Msg) (uikit.Model, uikit.Cmd) {
	if size, ok := msg.(uikit.WindowSizeMsg); ok {
		m.width = size.Width
		m.height = size.Height
	}
	return m, nil
}

func (m *runtimeInitialSizeModel) View() string {
	return fmt.Sprintf("%dx%d", m.width, m.height)
}

type fixedTViewScreenSize struct {
	width  int
	height int
}

func (s fixedTViewScreenSize) Size() (int, int) { return s.width, s.height }

func TestTViewRuntimeSeedsKnownScreenSizeBeforeFirstView(t *testing.T) {
	ctx := &AppContext{}
	model := &runtimeInitialSizeModel{}
	runtime := &tviewRuntime{root: RootModel{ctx: ctx, current: model}}

	if cmd := runtime.syncInitialScreenSize(fixedTViewScreenSize{width: 137, height: 41}); cmd != nil {
		t.Fatal("un resize inicial simple no debe producir comandos secundarios")
	}
	if ctx.Width != 137 || ctx.Height != 41 {
		t.Fatalf("AppContext quedó sin geometría inicial: got=%dx%d want=137x41", ctx.Width, ctx.Height)
	}
	if model.width != 137 || model.height != 41 {
		t.Fatalf("la pantalla lógica no recibió el resize inicial: got=%dx%d", model.width, model.height)
	}
	if got := runtime.root.View(); got != "137x41" {
		t.Fatalf("el primer View todavía usa geometría provisional: got=%q want=%q", got, "137x41")
	}
}

type runtimeThroughputScreen struct {
	seen atomic.Int64
}

func (m *runtimeThroughputScreen) Init() uikit.Cmd { return nil }

func (m *runtimeThroughputScreen) Update(msg uikit.Msg) (uikit.Model, uikit.Cmd) {
	if _, ok := msg.(runtimeThroughputMsg); ok {
		m.seen.Add(1)
	}
	return m, nil
}

func (m *runtimeThroughputScreen) View() string {
	return fmt.Sprintf("seen=%d", m.seen.Load())
}

func TestTViewModelLoopDoesNotWaitForFrameConsumer(t *testing.T) {
	screen := &runtimeThroughputScreen{}
	runtime := &tviewRuntime{
		root:     RootModel{current: screen},
		messages: newTViewMessageQueue(),
		frames:   newTViewFrameQueue(),
		stopped:  make(chan struct{}),
	}
	loopDone := make(chan struct{})
	go func() {
		defer close(loopDone)
		runtime.modelLoop()
	}()

	const total = 5000
	for index := 0; index < total; index++ {
		runtime.messages.push(runtimeThroughputMsg{})
	}

	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	poll := time.NewTicker(time.Millisecond)
	defer poll.Stop()
	for screen.seen.Load() < total {
		select {
		case <-poll.C:
		case <-deadline.C:
			close(runtime.stopped)
			<-loopDone
			t.Fatalf("el model loop quedó bloqueado sin consumidor de frames: procesó %d/%d", screen.seen.Load(), total)
		}
	}

	close(runtime.stopped)
	select {
	case <-loopDone:
	case <-time.After(time.Second):
		t.Fatal("el model loop no terminó al cerrar el runtime")
	}
}

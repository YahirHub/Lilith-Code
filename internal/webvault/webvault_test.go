package webvault

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/lilith/li/internal/interaction"
	"github.com/lilith/li/internal/sshremote"
)

type fakePrompt struct {
	mu     sync.Mutex
	values []string
	kinds  []interaction.SecretKind
}

func (p *fakePrompt) prompt(_ context.Context, kind interaction.SecretKind, title, message string, confirm bool, minLength int) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.kinds = append(p.kinds, kind)
	if len(p.values) == 0 {
		return "", context.Canceled
	}
	v := p.values[0]
	p.values = p.values[1:]
	return v, nil
}

func (p *fakePrompt) calls() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.kinds)
}

// newService crea una bóveda en un dir temporal con el prompt falso dado y
// la devuelve desbloqueada tras crearla con la maestra indicada.
func newService(t *testing.T, master string, capture *fakePrompt) (*Service, *sshremote.CredentialVault) {
	t.Helper()
	dir := t.TempDir()
	masterPrompt := &fakePrompt{values: []string{master}}
	vault := sshremote.NewCredentialVault(dir, masterPrompt.prompt)
	if err := vault.EnsureWritable(context.Background()); err != nil {
		t.Fatal(err)
	}
	return New(vault, capture.prompt), vault
}

func TestSitesOnlyDomainsAndLockedStates(t *testing.T) {
	capture := &fakePrompt{}
	svc, vault := newService(t, "maestra-1", capture)

	sites, err := svc.Sites(context.Background())
	if err != nil || len(sites) != 0 {
		t.Fatalf("sites=%v err=%v", sites, err)
	}
	if err := vault.SetWebEntry(sshremote.WebEntry{Domains: []string{"github.com"}, Username: "octo", Password: "pw"}); err != nil {
		t.Fatal(err)
	}
	sites, err = svc.Sites(context.Background())
	if err != nil || len(sites) != 1 || sites[0] != "github.com" {
		t.Fatalf("sites=%v err=%v", sites, err)
	}
	vault.Lock()
	if _, err := svc.Sites(context.Background()); !errors.Is(err, ErrLocked) {
		t.Fatalf("bloqueada: err=%v", err)
	}
	if _, err := svc.Lookup("github.com"); !errors.Is(err, ErrLocked) {
		t.Fatalf("lookup bloqueada: err=%v", err)
	}
}

func TestEnsureEntryCapturesOnDemand(t *testing.T) {
	capture := &fakePrompt{values: []string{"persona@example.com", "secreto-42"}}
	svc, _ := newService(t, "maestra-1", capture)

	entry, err := svc.EnsureEntry(context.Background(), "youtube.com")
	if err != nil {
		t.Fatal(err)
	}
	if entry.Username != "persona@example.com" || entry.Password != "secreto-42" {
		t.Fatalf("entrada=%#v", entry)
	}
	if capture.calls() != 2 {
		t.Fatalf("la captura debió pedir usuario y contraseña una vez: %d prompts", capture.calls())
	}
	if capture.kinds[1] != interaction.SecretBrowserPassword {
		t.Fatalf("el segundo prompt debió ser de contraseña de navegador: %v", capture.kinds)
	}
	// Segunda vez: ya existe, no se vuelve a pedir nada.
	again, err := svc.EnsureEntry(context.Background(), "www.youtube.com")
	if err != nil {
		t.Fatal(err)
	}
	if again.Username != entry.Username || capture.calls() != 2 {
		t.Fatalf("again=%#v prompts=%d", again, capture.calls())
	}
	// El payload de skills lleva los valores sólo por su canal (stdin).
	payload, err := svc.Payload(context.Background(), "youtube.com")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(payload), `"persona@example.com"`) || !strings.Contains(string(payload), `"secreto-42"`) {
		t.Fatalf("payload=%s", payload)
	}
}

func TestEnsureEntryLockedVaultDoesNotPrompt(t *testing.T) {
	capture := &fakePrompt{values: []string{"u", "p"}}
	svc, vault := newService(t, "maestra-1", capture)
	vault.Lock()
	if _, err := svc.EnsureEntry(context.Background(), "github.com"); !errors.Is(err, ErrLocked) {
		t.Fatalf("err=%v", err)
	}
	if capture.calls() != 0 {
		t.Fatal("con la bóveda bloqueada no debe dispararse ninguna captura")
	}
}

func TestCaptureCanceledLeavesNothing(t *testing.T) {
	capture := &fakePrompt{} // sin valores: el prompt devuelve cancelado
	svc, _ := newService(t, "maestra-1", capture)
	if _, err := svc.EnsureEntry(context.Background(), "github.com"); err == nil {
		t.Fatal("la captura cancelada debió fallar")
	}
	sites, err := svc.Sites(context.Background())
	if err != nil || len(sites) != 0 {
		t.Fatalf("sites=%v err=%v", sites, err)
	}
}

func TestPickLoginFields(t *testing.T) {
	f := func(sel, typ string, form, order int) FieldInfo {
		return FieldInfo{Selector: sel, Type: typ, Form: form, Order: order}
	}
	cases := []struct {
		name     string
		fields   []FieldInfo
		wantUser string
		wantPass string
		wantErr  bool
	}{
		{
			name:     "formulario clásico correo+contraseña",
			fields:   []FieldInfo{f("#email", "email", 0, 0), f("#pass", "password", 0, 1)},
			wantUser: "#email", wantPass: "#pass",
		},
		{
			name:     "usuario es el texto inmediatamente anterior en el mismo form",
			fields:   []FieldInfo{f("#news", "email", 0, 0), f("#user", "text", 1, 1), f("#pass", "password", 1, 2)},
			wantUser: "#user", wantPass: "#pass",
		},
		{
			name:     "sin formulario: documento completo",
			fields:   []FieldInfo{f("#u", "text", -1, 0), f("#p", "password", -1, 1)},
			wantUser: "#u", wantPass: "#p",
		},
		{
			name:     "sólo contraseña (segundo paso)",
			fields:   []FieldInfo{f("#p", "password", 0, 0)},
			wantPass: "#p",
		},
		{
			name:    "sin contraseña: error",
			fields:  []FieldInfo{f("#u", "text", 0, 0)},
			wantErr: true,
		},
		{
			name:     "buscador antes del login no cuenta como usuario si hay otro en el form",
			fields:   []FieldInfo{f("#q", "search", -1, 0), f("#user", "text", 0, 1), f("#pass", "password", 0, 2)},
			wantUser: "#user", wantPass: "#pass",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			user, pass, err := PickLoginFields(tc.fields)
			if tc.wantErr {
				if err == nil {
					t.Fatal("se esperaba error")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			gotUser := ""
			if user != nil {
				gotUser = user.Selector
			}
			if gotUser != tc.wantUser || pass == nil || pass.Selector != tc.wantPass {
				t.Fatalf("user=%q pass=%v", gotUser, pass)
			}
		})
	}
}

type fakePage struct {
	fieldsJSON string
	filled     map[string]string
	clicks     []string
	length     string
}

func (p *fakePage) Evaluate(_ context.Context, expr string, _ int) (string, error) {
	if strings.Contains(expr, "value.length") {
		return p.length, nil
	}
	return p.fieldsJSON, nil
}
func (p *fakePage) Click(_ context.Context, sel string) error {
	p.clicks = append(p.clicks, sel)
	return nil
}
func (p *fakePage) SetValue(_ context.Context, sel, value string, _ bool) error {
	if p.filled == nil {
		p.filled = map[string]string{}
	}
	p.filled[sel] = value
	return nil
}

func TestFillLoginHeuristicAndRedaction(t *testing.T) {
	page := &fakePage{
		fieldsJSON: `[{"selector":"#email","type":"email","name":"email","form":0,"order":0},{"selector":"#pass","type":"password","name":"pass","form":0,"order":1}]`,
		length:     "8",
	}
	entry := Entry{Domains: []string{"example.com"}, Username: "persona@example.com", Password: "secreto-42"}
	if err := FillLogin(context.Background(), page, entry); err != nil {
		t.Fatal(err)
	}
	if page.filled["#email"] != entry.Username || page.filled["#pass"] != entry.Password {
		t.Fatalf("filled=%v", page.filled)
	}
	// Tras rellenar, el redactor tapa los valores en cualquier salida.
	leaked := "el usuario persona@example.com escribió secreto-42 en el form"
	if got := RedactText(leaked); strings.Contains(got, "secreto-42") || strings.Contains(got, "persona@example.com") {
		t.Fatalf("la redacción falló: %q", got)
	}
}

func TestFillLoginEntrySelectorsWin(t *testing.T) {
	page := &fakePage{length: "3"}
	entry := Entry{Domains: []string{"x.com"}, Username: "u1", Password: "p1p", UserSelector: "#login-user", PassSelector: "#login-pass"}
	if err := FillLogin(context.Background(), page, entry); err != nil {
		t.Fatal(err)
	}
	if page.filled["#login-user"] != "u1" || page.filled["#login-pass"] != "p1p" {
		t.Fatalf("filled=%v", page.filled)
	}
}

func TestFillLoginNoPasswordField(t *testing.T) {
	page := &fakePage{fieldsJSON: `[{"selector":"#u","type":"text","name":"u","form":0,"order":0}]`, length: "0"}
	entry := Entry{Domains: []string{"x.com"}, Username: "u1", Password: "p1p"}
	err := FillLogin(context.Background(), page, entry)
	if err == nil || !strings.Contains(err.Error(), "contraseña") {
		t.Fatalf("err=%v", err)
	}
	if strings.Contains(err.Error(), "p1p") {
		t.Fatal("el error contiene la contraseña")
	}
}

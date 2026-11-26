package tools

// Tests del módulo experimental de bóveda web en la herramienta browser.
// El central es el de NO-FUGA: con una credencial sembrada, ningún
// resultado ni error de vault_sites/vault_fill (éxito parcial, bóveda
// bloqueada, captura bajo demanda, módulo apagado) puede contener el
// usuario ni la contraseña.

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	libbrowser "github.com/lilith/li/internal/browser"
	"github.com/lilith/li/internal/config"
	"github.com/lilith/li/internal/interaction"
	"github.com/lilith/li/internal/sshremote"
	"github.com/lilith/li/internal/webvault"
)

const (
	vaultTestUser = "vault-user-7f3"
	vaultTestPass = "vault-pass-9z!"
)

type secretQueue struct {
	mu     sync.Mutex
	values []string
	kinds  []interaction.SecretKind
}

func (q *secretQueue) prompt(_ context.Context, kind interaction.SecretKind, title, message string, confirm bool, minLength int) (string, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.kinds = append(q.kinds, kind)
	if len(q.values) == 0 {
		return "", context.Canceled
	}
	v := q.values[0]
	q.values = q.values[1:]
	return v, nil
}

func (q *secretQueue) push(values ...string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.values = append(q.values, values...)
}

// vaultTestEnv prepara un ConfigDir temporal con el módulo activado, la
// bóveda creada (maestra "maestra-test-1") y la credencial de example.com
// sembrada. Devuelve el Env y la bóveda compartida.
func vaultTestEnv(t *testing.T) (Env, *sshremote.CredentialVault, *secretQueue) {
	t.Helper()
	dir := t.TempDir()
	if err := config.Save(dir, config.Settings{WebVaultEnabled: true}); err != nil {
		t.Fatal(err)
	}
	q := &secretQueue{values: []string{"maestra-test-1"}}
	env := Env{Root: dir, ConfigDir: dir, RequestSecret: q.prompt}
	manager := sshremote.GetManager(dir, q.prompt, nil)
	vault := manager.Vault()
	if err := vault.EnsureWritable(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := vault.SetWebEntry(sshremote.WebEntry{
		Domains: []string{"example.com"}, Username: vaultTestUser, Password: vaultTestPass,
	}); err != nil {
		t.Fatal(err)
	}
	return env, vault, q
}

func assertNoVaultLeak(t *testing.T, label, out string, err error) {
	t.Helper()
	combined := out
	if err != nil {
		combined += "\n" + err.Error()
	}
	if strings.Contains(combined, vaultTestUser) || strings.Contains(combined, vaultTestPass) {
		t.Fatalf("%s filtró la credencial: out=%q err=%v", label, out, err)
	}
}

func TestVaultSitesReturnsOnlyDomains(t *testing.T) {
	env, _, _ := vaultTestEnv(t)
	out, err := runBrowser(context.Background(), map[string]any{"action": "vault_sites"}, env)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "example.com") {
		t.Fatalf("vault_sites debió listar el dominio: %q", out)
	}
	assertNoVaultLeak(t, "vault_sites", out, nil)
}

func TestVaultFillLockedVault(t *testing.T) {
	env, vault, _ := vaultTestEnv(t)
	vault.Lock()
	out, err := runBrowser(context.Background(), map[string]any{
		"action": "vault_fill", "session_id": "s1", "domain": "example.com",
	}, env)
	if err == nil || !strings.Contains(err.Error(), "bóveda bloqueada") {
		t.Fatalf("err=%v out=%q", err, out)
	}
	assertNoVaultLeak(t, "vault_fill bloqueada", out, err)
}

func TestVaultFillCapturesOnDemandWithoutLeaking(t *testing.T) {
	env, vault, q := vaultTestEnv(t)
	// Sin entrada para newsite.com: la acción debe disparar la captura
	// ante el usuario (usuario y contraseña por el prompt seguro) y
	// guardarla; después fallará por la sesión inexistente, y ni ese
	// error puede contener los valores capturados.
	q.push("nuevo-user-5x", "nueva-pass-6y")
	out, err := runBrowser(context.Background(), map[string]any{
		"action": "vault_fill", "session_id": "no-existe", "domain": "newsite.com",
	}, env)
	if err == nil {
		t.Fatalf("sin sesión debió fallar tras capturar: out=%q", out)
	}
	for _, secret := range []string{"nuevo-user-5x", "nueva-pass-6y", vaultTestUser, vaultTestPass} {
		if strings.Contains(out, secret) || strings.Contains(err.Error(), secret) {
			t.Fatalf("la captura/fallo filtró %q: out=%q err=%v", secret, out, err)
		}
	}
	entry, found, unlocked := vault.FindWebEntry("newsite.com")
	if !unlocked || !found {
		t.Fatalf("la captura debió guardar la entrada: found=%v unlocked=%v", found, unlocked)
	}
	if entry.Username != "nuevo-user-5x" || entry.Password != "nueva-pass-6y" {
		t.Fatalf("entrada guardada distinta: %#v", entry)
	}
}

func TestVaultFillSeededEntryReachesSessionCheck(t *testing.T) {
	env, _, _ := vaultTestEnv(t)
	// Con entrada sembrada y bóveda desbloqueada, el fallo debe ser el de
	// la sesión (no existe navegador en el test), nunca de bóveda, y sin
	// filtrar los valores.
	out, err := runBrowser(context.Background(), map[string]any{
		"action": "vault_fill", "session_id": "no-existe", "domain": "example.com",
	}, env)
	if err == nil {
		t.Fatalf("sin sesión debió fallar: out=%q", out)
	}
	if strings.Contains(err.Error(), "bóveda") {
		t.Fatalf("no debió fallar por la bóveda: %v", err)
	}
	assertNoVaultLeak(t, "vault_fill sembrada", out, err)
}

func TestVaultActionsRejectedWhenModuleOff(t *testing.T) {
	dir := t.TempDir()
	// Settings por defecto: módulo apagado. Ni siquiera debe crearse la
	// bóveda al intentar las acciones.
	env := Env{Root: dir, ConfigDir: dir}
	for _, action := range []string{"vault_sites", "vault_fill"} {
		_, err := runBrowser(context.Background(), map[string]any{
			"action": action, "session_id": "s1", "domain": "example.com",
		}, env)
		if err == nil || !strings.Contains(err.Error(), "bóveda web") {
			t.Fatalf("%s con el módulo apagado: err=%v", action, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, sshremote.SecretsFileName)); !os.IsNotExist(err) {
		t.Fatalf("con el módulo apagado no debió crearse la bóveda: %v", err)
	}
}

func TestRedactBrowserSnapshotCoversFilledValues(t *testing.T) {
	env, _, _ := vaultTestEnv(t)
	// Simula un relleno previo: los valores quedan registrados y el
	// snapshot que ecoa la página sale tachado.
	webvault.RegisterFilled(vaultTestUser, vaultTestPass)
	snap := redactBrowserSnapshot(env, libbrowser.Snapshot{
		Title: "Login",
		Text:  "Hola " + vaultTestUser + ", tu clave es " + vaultTestPass,
		Elements: []libbrowser.Element{
			{Ref: "e1", Tag: "input", Type: "text", Text: vaultTestUser},
		},
	})
	joined := snap.Text + "|" + snap.Elements[0].Text
	if strings.Contains(joined, vaultTestUser) || strings.Contains(joined, vaultTestPass) {
		t.Fatalf("el snapshot no salió redactado: %q", joined)
	}
	if got := redactBrowserText(env, "evaluate devolvió "+vaultTestPass); strings.Contains(got, vaultTestPass) {
		t.Fatalf("evaluate no salió redactado: %q", got)
	}
}

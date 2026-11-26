package sshremote

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
)

func seedWebVault(t *testing.T, dir string) *CredentialVault {
	t.Helper()
	q := &promptQueue{values: []string{"maestra-segura"}}
	vault := NewCredentialVault(dir, q.prompt)
	// Set con la bóveda inexistente dispara la creación (prompt de maestra).
	if err := vault.SetWebEntry(WebEntry{Domains: []string{"example.com"}, Username: "u", Password: "p"}); !errors.Is(err, ErrVaultLocked) {
		t.Fatalf("SetWebEntry sin desbloquear: err=%v, se esperaba ErrVaultLocked", err)
	}
	if err := vault.EnsureWritable(context.Background()); err != nil {
		t.Fatal(err)
	}
	return vault
}

func TestWebSectionSharesSSHPayloadAndMaster(t *testing.T) {
	dir := t.TempDir()
	vault := seedWebVault(t, dir)
	entry := WebEntry{
		Domains:  []string{"Example.com", "accounts.example.com"},
		Username: "persona@example.com",
		Password: "secreto-web",
		Note:     "cuenta principal",
	}
	if err := vault.SetWebEntry(entry); err != nil {
		t.Fatal(err)
	}
	// La sección web no toca el conteo SSH ni crea otro archivo.
	status, err := vault.Status()
	if err != nil || !status.Exists || status.SecretServerCount != 0 {
		t.Fatalf("status=%#v err=%v", status, err)
	}
	domains, unlocked := vault.ListWebDomains()
	if !unlocked || len(domains) != 1 || domains[0] != "example.com" {
		t.Fatalf("domains=%v unlocked=%v", domains, unlocked)
	}
	// El archivo cifrado no contiene los valores en claro.
	data, err := readVaultFile(vault)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(data, "secreto-web") || strings.Contains(data, "persona@example.com") {
		t.Fatal("el archivo de la bóveda contiene credenciales web en claro")
	}
	// Reapertura con la misma maestra: la sección web persiste.
	q2 := &promptQueue{values: []string{"maestra-segura"}}
	vault2 := NewCredentialVault(dir, q2.prompt)
	if _, unlocked := vault2.ListWebDomains(); unlocked {
		t.Fatal("la bóveda nueva no debería nacer desbloqueada")
	}
	if err := vault2.Unlock(context.Background()); err != nil {
		t.Fatal(err)
	}
	got, found, unlocked := vault2.FindWebEntry("https://accounts.example.com/login")
	if !unlocked || !found {
		t.Fatalf("found=%v unlocked=%v", found, unlocked)
	}
	if got.Username != entry.Username || got.Password != entry.Password {
		t.Fatalf("entrada distinta: %#v", got)
	}
}

func TestFindWebEntryMatchingRules(t *testing.T) {
	dir := t.TempDir()
	vault := seedWebVault(t, dir)
	if err := vault.SetWebEntry(WebEntry{Domains: []string{"youtube.com"}, Username: "u", Password: "p"}); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		in    string
		found bool
	}{
		{"youtube.com", true},
		{"www.youtube.com", true},
		{"https://music.youtube.com/watch?v=1", true},
		{"YOUTUBE.COM", true},
		{"notyoutube.com", false},
		{"youtube.com.evil.com", false},
		{"google.com", false},
		{"", false},
	}
	for _, tc := range cases {
		_, found, unlocked := vault.FindWebEntry(tc.in)
		if !unlocked {
			t.Fatal("la bóveda debería estar desbloqueada")
		}
		if found != tc.found {
			t.Errorf("FindWebEntry(%q) found=%v, se esperaba %v", tc.in, found, tc.found)
		}
	}
}

func TestWebSectionLockedBehavior(t *testing.T) {
	dir := t.TempDir()
	vault := seedWebVault(t, dir)
	vault.Lock()
	if _, unlocked := vault.ListWebDomains(); unlocked {
		t.Fatal("tras Lock, ListWebDomains debe reportar bloqueada")
	}
	if _, _, unlocked := vault.FindWebEntry("example.com"); unlocked {
		t.Fatal("tras Lock, FindWebEntry debe reportar bloqueada")
	}
	if err := vault.SetWebEntry(WebEntry{Domains: []string{"x.com"}, Username: "u", Password: "p"}); !errors.Is(err, ErrVaultLocked) {
		t.Fatalf("SetWebEntry bloqueada: err=%v", err)
	}
}

func readVaultFile(v *CredentialVault) (string, error) {
	data, err := os.ReadFile(v.Path())
	return string(data), err
}

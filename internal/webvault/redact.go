package webvault

import (
	"sort"
	"strings"
	"sync"
)

// Redacción de salidas: cada valor que la bóveda rellena (usuario y
// contraseña) queda registrado en memoria durante el proceso, y las
// salidas del navegador que el modelo puede leer (evaluate, text, html,
// response_body, snapshots) pasan por RedactText antes de devolverse.
// Así, aunque la página ecoe el valor o un evaluate lo lea del DOM, el
// resultado que cruza al modelo lo trae tachado.
//
// Límites honestos: el registro es por proceso (se olvida al cerrar
// Lilith), sólo cubre valores de longitud >= 3 (uno más corto tacharía
// medio JSON) y no puede impedir una exfiltración deliberada vía
// JavaScript arbitrario (p. ej. leer el valor carácter a carácter y
// devolver los códigos): con evaluate libre eso no es cerrable desde
// esta capa, igual que en cualquier gestor de contraseñas con autocompletado.

const redactionMark = "•••"
const maxTrackedSecrets = 128
const minTrackedLength = 3

type secretRedactor struct {
	mu     sync.Mutex
	values map[string]struct{}
	order  []string
}

var redactor = &secretRedactor{values: map[string]struct{}{}}

// RegisterFilled registra valores recién rellenados por la bóveda para su
// redacción en salidas posteriores.
func RegisterFilled(values ...string) {
	redactor.add(values...)
}

func (r *secretRedactor) add(values ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, v := range values {
		if len(v) < minTrackedLength {
			continue
		}
		if _, ok := r.values[v]; ok {
			continue
		}
		r.values[v] = struct{}{}
		r.order = append(r.order, v)
		for len(r.order) > maxTrackedSecrets {
			delete(r.values, r.order[0])
			r.order = r.order[1:]
		}
	}
}

func (r *secretRedactor) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := append([]string{}, r.order...)
	// Primero los valores más largos: si uno contiene a otro, el tachado
	// del largo no debe dejar el corto a la vista.
	sort.Slice(out, func(i, j int) bool { return len(out[i]) > len(out[j]) })
	return out
}

// RedactText sustituye cualquier valor registrado por la marca de
// redacción. Sin valores registrados es la identidad.
func RedactText(s string) string {
	if s == "" {
		return s
	}
	for _, v := range redactor.snapshot() {
		if strings.Contains(s, v) {
			s = strings.ReplaceAll(s, v, redactionMark)
		}
	}
	return s
}

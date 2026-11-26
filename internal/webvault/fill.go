package webvault

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Relleno de formularios de login. La enumeración de campos corre en la
// página pero NUNCA lee valores: sólo metadatos (tipo, nombre, selector,
// formulario y orden) con los que PickLoginFields elige en Go. La escritura
// usa las mismas primitivas que fill_secret (Click + SetValue de la sesión,
// que emiten los eventos que los frameworks esperan).

// FieldInfo describe un campo visible del formulario, sin ningún valor.
type FieldInfo struct {
	Selector string `json:"selector"`
	Type     string `json:"type"`
	Name     string `json:"name"`
	Form     int    `json:"form"`
	Order    int    `json:"order"`
}

// Page es la superficie mínima del navegador que el relleno necesita; la
// satisface *browser.Session sin que este paquete dependa de chromedp.
type Page interface {
	Evaluate(ctx context.Context, expression string, maxBytes int) (string, error)
	Click(ctx context.Context, selector string) error
	SetValue(ctx context.Context, selector, value string, appendValue bool) error
}

// enumerateScript lista los campos de texto/contraseña visibles con sus
// metadatos. No accede a .value en ningún punto.
const enumerateScript = `(() => {
  const visible = (el) => {
    const s = getComputedStyle(el);
    const r = el.getBoundingClientRect();
    return s.visibility !== 'hidden' && s.display !== 'none' && Number(s.opacity || 1) > 0 && r.width > 0 && r.height > 0;
  };
  const esc = (v) => window.CSS && CSS.escape ? CSS.escape(v) : String(v).replace(/[^a-zA-Z0-9_-]/g, '\\$&');
  const selector = (el) => {
    if (el.id) return '#' + esc(el.id);
    for (const attr of ['data-testid','data-test','data-qa']) {
      const v = el.getAttribute(attr);
      if (v) return '[' + attr + '="' + String(v).replace(/"/g, '\\"') + '"]';
    }
    const name = el.getAttribute('name');
    if (name) {
      const candidate = el.tagName.toLowerCase() + '[name="' + String(name).replace(/"/g, '\\"') + '"]';
      if (document.querySelectorAll(candidate).length === 1) return candidate;
    }
    const parts = [];
    let node = el;
    while (node && node.nodeType === 1 && node !== document.documentElement) {
      let part = node.tagName.toLowerCase();
      const parent = node.parentElement;
      if (parent) {
        const same = Array.from(parent.children).filter(x => x.tagName === node.tagName);
        if (same.length > 1) part += ':nth-of-type(' + (same.indexOf(node) + 1) + ')';
      }
      parts.unshift(part);
      if (parts.length >= 7) break;
      node = parent;
    }
    return parts.join(' > ');
  };
  const forms = Array.from(document.querySelectorAll('form'));
  const types = ['password','text','email','tel','search','url','number'];
  const out = [];
  const nodes = Array.from(document.querySelectorAll('input'));
  for (const el of nodes) {
    const type = (el.getAttribute('type') || 'text').toLowerCase();
    if (!types.includes(type) || el.disabled || !visible(el)) continue;
    out.push({
      selector: selector(el),
      type: type,
      name: el.getAttribute('name') || '',
      form: el.form ? forms.indexOf(el.form) : -1,
      order: out.length
    });
  }
  return JSON.stringify(out);
})()`

func isUserFieldType(t string) bool {
	switch t {
	case "", "text", "email", "tel", "search", "url", "number":
		return true
	}
	return false
}

// PickLoginFields aplica la heurística de login sobre los metadatos: para
// cada campo de contraseña visible (en orden de documento) se busca el
// campo de usuario inmediatamente anterior dentro del mismo formulario (o
// del documento si el campo no está en un form). Si ningún campo de
// contraseña tiene usuario previo, se devuelve sólo la primera contraseña
// (logins partidos en dos pasos, p. ej. primero usuario y luego
// contraseña). Sin campo de contraseña, error explícito.
func PickLoginFields(fields []FieldInfo) (user, pass *FieldInfo, err error) {
	var passwords []*FieldInfo
	for i := range fields {
		if fields[i].Type == "password" {
			passwords = append(passwords, &fields[i])
		}
	}
	if len(passwords) == 0 {
		return nil, nil, errors.New("no se encontró un campo de contraseña visible en la página")
	}
	for _, p := range passwords {
		var best *FieldInfo
		for i := range fields {
			f := &fields[i]
			if f.Order >= p.Order || !isUserFieldType(f.Type) {
				continue
			}
			if p.Form >= 0 && f.Form != p.Form {
				continue
			}
			if best == nil || f.Order > best.Order {
				best = f
			}
		}
		if best != nil {
			return best, p, nil
		}
	}
	return nil, passwords[0], nil
}

// FillLogin rellena el formulario de login de la página activa con la
// credencial dada. Los selectores guardados en la entrada mandan sobre la
// heurística. Al terminar, los valores quedan registrados en el redactor
// del módulo para que ninguna salida posterior del navegador los devuelva
// por accidente. Los errores nunca contienen los valores.
func FillLogin(ctx context.Context, page Page, entry Entry) error {
	userSel := strings.TrimSpace(entry.UserSelector)
	passSel := strings.TrimSpace(entry.PassSelector)
	if userSel == "" || passSel == "" {
		raw, err := page.Evaluate(ctx, enumerateScript, 20000)
		if err != nil {
			return err
		}
		var fields []FieldInfo
		if err := json.Unmarshal([]byte(raw), &fields); err != nil {
			return fmt.Errorf("decodificar los campos del formulario: %w", err)
		}
		user, pass, err := PickLoginFields(fields)
		if err != nil {
			return err
		}
		if userSel == "" && user != nil {
			userSel = user.Selector
		}
		if passSel == "" {
			passSel = pass.Selector
		}
	}
	if passSel == "" {
		return errors.New("no se encontró un campo de contraseña visible en la página")
	}
	if userSel != "" && entry.Username != "" {
		if err := page.Click(ctx, userSel); err != nil {
			return fmt.Errorf("campo de usuario no rellenable: %w", err)
		}
		if err := page.SetValue(ctx, userSel, entry.Username, false); err != nil {
			return fmt.Errorf("campo de usuario no rellenable: %w", err)
		}
	}
	if err := page.Click(ctx, passSel); err != nil {
		return fmt.Errorf("campo de contraseña no rellenable: %w", err)
	}
	if err := page.SetValue(ctx, passSel, entry.Password, false); err != nil {
		return fmt.Errorf("campo de contraseña no rellenable: %w", err)
	}
	// Verificación sin leer el valor: sólo su longitud cruza de vuelta.
	if raw, err := page.Evaluate(ctx, passwordLengthScript(passSel), 100); err == nil {
		if n, perr := parseLength(raw); perr == nil && n <= 0 {
			return errors.New("el campo de contraseña quedó vacío tras el relleno")
		}
	}
	RegisterFilled(entry.Username, entry.Password)
	return nil
}

func passwordLengthScript(selector string) string {
	sel, _ := json.Marshal(selector)
	return fmt.Sprintf(`(() => { const el = document.querySelector(%s); return el ? String(el.value.length) : '-1'; })()`, sel)
}

func parseLength(raw string) (int, error) {
	s := strings.Trim(strings.TrimSpace(raw), `"`)
	return strconv.Atoi(s)
}

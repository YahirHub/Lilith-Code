package mcp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

// OAuthConfig es la forma parseada del objeto `oauth` de un servidor
// remoto (en lilith.json). Todos los valores admiten la expansión
// {env:VAR}, aplicada al parsear.
type OAuthConfig struct {
	// ClientID y ClientSecret habilitan el grant client_credentials:
	// Lilith pide el token sin intervención del usuario y lo cachea
	// hasta que caduca.
	ClientID     string
	ClientSecret string
	Scope        string
	// TokenURL fija el endpoint de token y salta el descubrimiento
	// (.well-known). Sin él se descubre desde el origen del servidor.
	TokenURL string
	// AccessToken es un bearer estático: equivale a configurar el
	// header Authorization, sin flujo alguno.
	AccessToken string
}

// tokenSource produce el valor completo del header Authorization
// ("Bearer ...") para las peticiones a un servidor remoto protegido.
type tokenSource interface {
	Authorization(ctx context.Context) (string, error)
}

type staticTokenSource struct{ value string }

func (s staticTokenSource) Authorization(context.Context) (string, error) { return s.value, nil }

// resolveOAuth decide cómo se autentica un servidor marcado con
// `oauth`. Devuelve (nil, nil) cuando la configuración ya trae un
// header Authorization explícito: ese header manda y no hay flujo.
// Sin credenciales utilizables devuelve el error explícito del flujo
// authorization_code, que sigue pendiente (ver oauthAuthorizationCodeError).
func resolveOAuth(cfg ServerConfig) (tokenSource, error) {
	for k := range cfg.Headers {
		if strings.EqualFold(k, "Authorization") {
			return nil, nil
		}
	}
	oc := cfg.OAuthCfg
	if oc != nil {
		if tok := strings.TrimSpace(oc.AccessToken); tok != "" {
			return staticTokenSource{value: "Bearer " + tok}, nil
		}
		if strings.TrimSpace(oc.ClientID) != "" && strings.TrimSpace(oc.ClientSecret) != "" {
			return &clientCredentialsSource{
				cfg:       *oc,
				serverURL: os.ExpandEnv(cfg.URL),
				http:      &http.Client{Timeout: 30 * time.Second},
			}, nil
		}
	}
	return nil, errors.New(oauthAuthorizationCodeError)
}

// oauthAuthorizationCodeError es el error explícito para los servidores
// cuyo único camino es el flujo authorization_code con navegador: la
// TUI no puede abrir el navegador ni recibir el callback, así que el
// flujo queda documentado como pendiente y el error dice qué hacer.
const oauthAuthorizationCodeError = "el servidor requiere OAuth con flujo authorization_code (navegador), aún no implementado en Lilith; alternativas: un header Authorization con un token válido, oauth.accessToken con un bearer estático, o oauth.clientId + oauth.clientSecret para el grant client_credentials"

// applyHeaders aplica los headers configurados y, si el servidor
// resolvió una fuente OAuth, el Authorization vigente. El error de la
// fuente se ignora aquí a propósito: Connect ya validó la fuente al
// conectar, y un fallo de refresco posterior debe verse como la
// respuesta 401 del servidor, no como un fallo local sin contexto.
func (cfg ServerConfig) applyHeaders(ctx context.Context, h http.Header) {
	for k, v := range cfg.Headers {
		h.Set(k, os.ExpandEnv(v))
	}
	if cfg.authz != nil {
		if v, err := cfg.authz.Authorization(ctx); err == nil && v != "" {
			h.Set("Authorization", v)
		}
	}
}

// clientCredentialsSource implementa el grant client_credentials
// (RFC 6749 §4.4) con autenticación client_secret_basic y caché del
// token hasta poco antes de su caducidad.
type clientCredentialsSource struct {
	cfg       OAuthConfig
	serverURL string
	http      *http.Client

	mu       sync.Mutex
	token    string
	expiry   time.Time
	tokenURL string
}

func (s *clientCredentialsSource) Authorization(ctx context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.token != "" && time.Now().Before(s.expiry) {
		return "Bearer " + s.token, nil
	}
	if s.tokenURL == "" {
		endpoint, err := s.discoverTokenEndpoint(ctx)
		if err != nil {
			return "", err
		}
		s.tokenURL = endpoint
	}
	form := url.Values{"grant_type": {"client_credentials"}}
	if scope := strings.TrimSpace(s.cfg.Scope); scope != "" {
		form.Set("scope", scope)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	cred := base64.StdEncoding.EncodeToString([]byte(url.QueryEscape(s.cfg.ClientID) + ":" + url.QueryEscape(s.cfg.ClientSecret)))
	req.Header.Set("Authorization", "Basic "+cred)
	resp, err := s.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("oauth client_credentials: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("oauth client_credentials: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var tok struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &tok); err != nil || tok.AccessToken == "" {
		return "", errors.New("oauth client_credentials: respuesta de token inválida")
	}
	s.token = tok.AccessToken
	ttl := time.Duration(tok.ExpiresIn) * time.Second
	if ttl <= 0 {
		ttl = time.Hour
	}
	// Margen de 30 s para no usar un token que caduca a mitad de petición.
	if ttl > 30*time.Second {
		ttl -= 30 * time.Second
	}
	s.expiry = time.Now().Add(ttl)
	return "Bearer " + s.token, nil
}

// discoverTokenEndpoint localiza el token endpoint del servidor de
// autorización: primero el metadata del propio origen
// (/.well-known/oauth-authorization-server, RFC 8414) y, si no está,
// la cadena de recurso protegido de RFC 9728
// (/.well-known/oauth-protected-resource → authorization_servers[0] →
// su metadata). TokenURL en la config salta todo esto.
func (s *clientCredentialsSource) discoverTokenEndpoint(ctx context.Context) (string, error) {
	if fixed := strings.TrimSpace(s.cfg.TokenURL); fixed != "" {
		return fixed, nil
	}
	u, err := url.Parse(s.serverURL)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "", fmt.Errorf("oauth: URL de servidor inválida para descubrimiento: %q", s.serverURL)
	}
	origin := u.Scheme + "://" + u.Host
	if endpoint, err := s.fetchTokenEndpoint(ctx, origin+"/.well-known/oauth-authorization-server"); err == nil {
		return endpoint, nil
	}
	var resource struct {
		AuthorizationServers []string `json:"authorization_servers"`
	}
	if err := s.getJSON(ctx, origin+"/.well-known/oauth-protected-resource", &resource); err == nil && len(resource.AuthorizationServers) > 0 {
		as := strings.TrimSuffix(resource.AuthorizationServers[0], "/")
		if endpoint, err := s.fetchTokenEndpoint(ctx, as+"/.well-known/oauth-authorization-server"); err == nil {
			return endpoint, nil
		}
	}
	return "", errors.New("oauth: no se encontró token endpoint por descubrimiento (.well-known); fija oauth.tokenUrl en la configuración")
}

func (s *clientCredentialsSource) fetchTokenEndpoint(ctx context.Context, metadataURL string) (string, error) {
	var md struct {
		TokenEndpoint string `json:"token_endpoint"`
	}
	if err := s.getJSON(ctx, metadataURL, &md); err != nil {
		return "", err
	}
	if md.TokenEndpoint == "" {
		return "", errors.New("oauth: el metadata no declara token_endpoint")
	}
	return md.TokenEndpoint, nil
}

func (s *clientCredentialsSource) getJSON(ctx context.Context, rawURL string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	resp, err := s.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 256*1024)).Decode(out)
}
